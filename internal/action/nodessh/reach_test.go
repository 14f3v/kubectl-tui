package nodessh

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeHosts is what the fake ssh -G knows, as JSON: its output for each destination.
const fakeHosts = "KUBETUI_FAKE_SSH_HOSTS"

// fakeConfig acts as ssh -G. An unknown destination fails, as a bad config does.
func fakeConfig(args []string) (status int) {
	hosts := map[string]string{}
	_ = json.Unmarshal([]byte(os.Getenv(fakeHosts)), &hosts)
	conf, ok := hosts[args[len(args)-1]]
	if !ok || args[0] != "-G" || args[len(args)-2] != "--" {
		return sshFailed
	}
	if i := slices.Index(args, "-p"); i > 0 {
		conf = "port " + args[i+1] + "\n" + conf
	}
	fmt.Print(conf)
	return 0
}

// reachWith runs reach for dest against a fake ssh that knows hosts.
func reachWith(t *testing.T, ctx context.Context, hosts map[string]string, dest string) error {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	known, _ := json.Marshal(hosts)
	t.Setenv(fakeMode, "config")
	t.Setenv(fakeHosts, string(known))
	return reach(ctx, exe, dest)
}

// listening returns a port something answers on, and one nothing does.
func listening(t *testing.T) (open, closed string) {
	t.Helper()
	port := func(l net.Listener) string { return fmt.Sprint(l.Addr().(*net.TCPAddr).Port) }
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer gone.Close()
	return port(l), port(gone)
}

func TestReachAsksTheFirstMachineOnTheWay(t *testing.T) {
	open, closed := listening(t)
	up, down := "hostname 127.0.0.1\nport "+open+"\n", "hostname 127.0.0.1\nport "+closed+"\n"
	for _, tc := range []struct {
		name  string
		hosts map[string]string
		fails bool
	}{
		{"it answers", map[string]string{"node": up}, false},
		{"it does not", map[string]string{"node": down}, true},
		{"the jump host answers", map[string]string{"node": down + "proxyjump gate\n", "gate": up}, false},
		{"the jump host does not", map[string]string{"node": up + "proxyjump gate\n", "gate": down}, true},
		{"only the first of several counts", map[string]string{"node": up + "proxyjump ops@gate,inner\n", "ops@gate": down, "inner": up}, true},
		{"a jump host behind another", map[string]string{"node": up + "proxyjump gate\n", "gate": up + "proxyjump outer\n", "outer": down}, true},
		{"jump hosts in a loop", map[string]string{"node": down + "proxyjump node\n"}, false},
		{"a proxy command", map[string]string{"node": down + "proxycommand nc %h %p\n"}, false},
		{"neither, spelled out", map[string]string{"node": down + "proxyjump none\nproxycommand none\n"}, true},
		{"ssh cannot say", nil, false},
		{"a name only ssh may know", map[string]string{"node": "hostname no-such-host.invalid\nport 22\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := reachWith(t, t.Context(), tc.hosts, "node")
			if (err != nil) != tc.fails {
				t.Fatalf("reach = %v, want an error: %v", err, tc.fails)
			}
			if want := "connect to host 127.0.0.1 port " + closed + ": "; err != nil && !strings.HasPrefix(err.Error(), want) {
				t.Errorf("reach = %q, want it to start with %q", err, want)
			}
		})
	}
}

// The port of a ProxyJump entry goes before the one in that host's own entry.
func TestReachUsesTheJumpHostsPort(t *testing.T) {
	open, closed := listening(t)
	hosts := map[string]string{"node": "hostname x\nport 22\nproxyjump gate:" + closed + "\n", "gate": "hostname 127.0.0.1\n"}
	if err := reachWith(t, t.Context(), hosts, "node"); err == nil {
		t.Error("a jump host with nothing on its port was said to answer")
	}
	hosts["node"] = "hostname x\nport 22\nproxyjump gate:" + open + "\n"
	if err := reachWith(t, t.Context(), hosts, "node"); err != nil {
		t.Errorf("reach = %v", err)
	}
}

func TestReachCancelled(t *testing.T) {
	open, _ := listening(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := reachWith(t, ctx, map[string]string{"node": "hostname 127.0.0.1\nport " + open + "\n"}, "node")
	if err == nil || err.Error() != "cancelled" {
		t.Errorf("reach = %v, want cancelled", err)
	}
}

func TestJumpArgs(t *testing.T) {
	for jump, want := range map[string]string{
		"gate":                     "-- gate",
		"ops@gate":                 "-- ops@gate",
		"ops@gate:2222":            "-p 2222 -- ops@gate",
		"[fd00::1]:2222":           "-p 2222 -- fd00::1",
		"ops@[fd00::1]":            "-- ops@fd00::1",
		"fd00::1":                  "-- fd00::1",
		"ssh://ops@gate:2222/":     "-p 2222 -- ops@gate",
		"me@corp.example@gate:222": "-p 222 -- me@corp.example@gate",
	} {
		if got := strings.Join(jumpArgs(jump), " "); got != want {
			t.Errorf("jumpArgs(%q) = %q, want %q", jump, got, want)
		}
	}
}

func TestDialFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	_, err := new(net.Dialer).DialContext(ctx, "tcp", "192.0.2.1:22")
	if got := dialFailure(err, 10*time.Second); got != "no answer in 10s" {
		t.Errorf("a host that does not answer: %q", got)
	}
	_, closed := listening(t)
	_, err = net.Dial("tcp", "127.0.0.1:"+closed)
	if got := dialFailure(err, time.Second); !strings.Contains(got, "refused") || strings.Contains(got, "127.0.0.1") {
		t.Errorf("a closed port: %q, want only the reason", got)
	}
}
