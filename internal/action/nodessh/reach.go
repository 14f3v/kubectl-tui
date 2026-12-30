package nodessh

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// reachTimeout is how long Reach waits for an answer when the ssh config sets no
// ConnectTimeout. Without one ssh waits as long as the system does, over a minute.
const reachTimeout = 10 * time.Second

// maxJumps bounds how many jump hosts Reach follows, in case they form a loop.
const maxJumps = 8

// Reach waits until the first machine ssh would connect to for dest answers: dest
// itself, or the first jump host on the way to it. ssh can only be interrupted while
// it holds the terminal, so asking first is what lets the TUI stay up, and offer a way
// out, for a machine that never answers.
//
// It returns nil when it cannot tell, as with a ProxyCommand, and leaves it to ssh.
func Reach(ctx context.Context, dest string) error { return reach(ctx, "ssh", dest) }

func reach(ctx context.Context, program, dest string) error {
	args := []string{"--", dest}
	for range maxJumps {
		conf := effective(ctx, program, args)
		jump, _, _ := strings.Cut(conf["proxyjump"], ",")
		switch {
		case ctx.Err() != nil:
			return errCancelled
		case isSet(jump):
			args = jumpArgs(jump)
		case isSet(conf["proxycommand"]) || conf["hostname"] == "" || conf["port"] == "":
			return nil
		default:
			return dial(ctx, conf)
		}
	}
	return nil
}

var errCancelled = errors.New("cancelled")

func isSet(v string) bool { return v != "" && v != "none" }

// effective is the configuration ssh itself says it would use, by lower-case keyword.
// It is empty when ssh cannot say.
func effective(ctx context.Context, program string, args []string) map[string]string {
	cmd := exec.CommandContext(ctx, program, append([]string{"-G"}, args...)...)
	// A command run by a "Match exec" may outlive ssh and hold its output open.
	cmd.WaitDelay = stderrWait
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	conf := map[string]string{}
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan(); {
		if k, v, ok := strings.Cut(strings.TrimSpace(lines.Text()), " "); ok {
			conf[strings.ToLower(k)] = v
		}
	}
	return conf
}

// jumpArgs turns a ProxyJump entry, [user@]host[:port] or an ssh:// URI, into the
// arguments that name the same machine to ssh.
func jumpArgs(jump string) []string {
	jump = strings.TrimSuffix(strings.TrimPrefix(jump, "ssh://"), "/")
	user, host := "", jump
	if i := strings.LastIndexByte(jump, '@'); i >= 0 {
		user, host = jump[:i+1], jump[i+1:]
	}
	if h, port, err := net.SplitHostPort(host); err == nil {
		return []string{"-p", port, "--", user + h}
	}
	return []string{"--", user + strings.Trim(host, "[]")}
}

// dial connects to the address in conf and hangs up again.
func dial(ctx context.Context, conf map[string]string) error {
	limit := reachTimeout
	if s, err := strconv.Atoi(conf["connecttimeout"]); err == nil && s > 0 {
		limit = time.Duration(s) * time.Second
	}
	network := "tcp"
	switch conf["addressfamily"] {
	case "inet":
		network = "tcp4"
	case "inet6":
		network = "tcp6"
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(limited, network, net.JoinHostPort(conf["hostname"], conf["port"]))
	if err == nil {
		return conn.Close()
	}
	if ctx.Err() != nil {
		return errCancelled
	}
	reason := dialFailure(err, limit)
	if reason == "" {
		return nil
	}
	return fmt.Errorf("connect to host %s port %s: %s", conf["hostname"], conf["port"], reason)
}

// dialFailure words why a connection failed, or is empty when ssh might still make it:
// it looks names up in its own way.
func dialFailure(err error, limit time.Duration) string {
	var (
		lookup *net.DNSError
		sys    *os.SyscallError
		timed  net.Error
	)
	switch {
	case errors.As(err, &lookup):
		return ""
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timed) && timed.Timeout():
		return fmt.Sprintf("no answer in %s", limit)
	case errors.As(err, &sys):
		return sys.Err.Error()
	}
	return err.Error()
}
