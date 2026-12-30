package nodessh

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests run this test binary in place of ssh. It acts as one when fakeMode
// is set, which Cmd's child inherits; no test runs the real ssh.
const (
	fakeMode   = "KUBETUI_FAKE_SSH"
	fakeStatus = "KUBETUI_FAKE_SSH_STATUS" // exit status, 0 when unset
	fakeStderr = "KUBETUI_FAKE_SSH_STDERR" // written to stderr before the exit
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeMode); mode != "" {
		os.Exit(fakeSSH(mode))
	}
	os.Exit(m.Run())
}

func fakeSSH(mode string) (status int) {
	status, _ = strconv.Atoi(os.Getenv(fakeStatus))
	switch mode {
	case "config":
		return fakeConfig(os.Args[1:])
	case "exit":
	case "args":
		_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
	case "streams":
		for name, f := range map[string]*os.File{"stdin": os.Stdin, "stdout": os.Stdout} {
			fi, err := f.Stat()
			fmt.Printf("%s is a file: %v\n", name, err == nil && fi.Mode().IsRegular())
		}
	case "chatty":
		// Goes on only once the first message has been seen, and answered.
		fmt.Fprint(os.Stderr, "first message\r\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		for i := range 2000 {
			fmt.Fprintf(os.Stderr, "message %d\r\n", i)
		}
	case "leave a child":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), fakeMode+"=hold")
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 254
		}
		fmt.Printf("child=%d\n", child.Process.Pid)
	case "hold":
		time.Sleep(30 * time.Second)
	case "interrupted":
		if runtime.GOOS == "windows" {
			os.Exit(-1073741510) // 0xC000013A, what Ctrl+C ends a console program with
		}
		signalSelf(os.Interrupt)
	case "killed":
		signalSelf(os.Kill)
	default:
		panic("unknown fake ssh mode " + mode)
	}
	fmt.Fprint(os.Stderr, os.Getenv(fakeStderr))
	return status
}

func signalSelf(sig os.Signal) {
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Signal(sig)
	}
	time.Sleep(30 * time.Second) // the signal ends the process
}

// fake returns a session on ops@10.0.0.5 that runs the fake ssh.
func fake(t *testing.T, mode string) *Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeMode, mode)
	// Under -race a program that exits 0 sleeps for a second first, by default.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	c := New("ops@10.0.0.5")
	c.program = exe
	c.SetStdin(strings.NewReader(""))
	c.SetStdout(io.Discard)
	c.SetStderr(io.Discard)
	return c
}

// run is c.Run, given up on after limit.
func run(t *testing.T, c *Cmd, limit time.Duration) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.Run() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("Run did not return within %s", limit)
		return nil
	}
}

const runLimit = 20 * time.Second

func tempFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "stream"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func contents(t *testing.T, f *os.File) string {
	t.Helper()
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunPassesTheDestinationAfterADoubleDash(t *testing.T) {
	c := fake(t, "args")
	var out bytes.Buffer
	c.SetStdout(&out)
	if err := run(t, c, runLimit); err != nil {
		t.Fatal(err)
	}
	if want := `["--","ops@10.0.0.5"]`; !strings.Contains(out.String(), want) {
		t.Fatalf("ssh got other arguments than %s:\n%q", want, out.String())
	}
}

// TestRunReadiesTheTerminal pins that the session goes through execshell.Handoff,
// so the screen is cleared before ssh writes and mouse reporting is off after it.
func TestRunReadiesTheTerminal(t *testing.T) {
	c := fake(t, "args")
	var out bytes.Buffer
	c.SetStdout(&out)
	if err := run(t, c, runLimit); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.HasPrefix(got, "\x1b[2J\x1b[H") || !strings.HasSuffix(got, "\x1b[?1006l") {
		t.Fatalf("output is not wrapped in the terminal handoff: %q", got)
	}
	if banner, _, _ := strings.Cut(got, "\n"); !strings.Contains(banner, "connecting to ops@10.0.0.5") {
		t.Fatalf("banner %q does not name the destination", banner)
	}
}

// TestRunHandsOverStdinAndStdout pins that ssh gets the terminal itself. Behind a
// pipe it would neither ask for a pty nor see the window's size, and the copy into
// the pipe would swallow the first key pressed after the session.
func TestRunHandsOverStdinAndStdout(t *testing.T) {
	c := fake(t, "streams")
	in, out := tempFile(t), tempFile(t)
	c.SetStdin(in)
	c.SetStdout(out)
	if err := run(t, c, runLimit); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stdin is a file: true", "stdout is a file: true"} {
		if got := contents(t, out); !strings.Contains(got, want) {
			t.Errorf("ssh did not get the stream as given: want %q in %q", want, got)
		}
	}
}

func TestRunReportsOnlySSHFailures(t *testing.T) {
	const closed = "Connection to 10.0.0.5 closed.\r\n"
	for _, c := range []struct {
		name   string
		status int
		stderr string
		want   string // the error's text; "" for none
	}{
		{name: "clean exit", status: 0, stderr: closed},
		{name: "last command failed", status: 1, stderr: closed},
		{name: "last command not found", status: 127, stderr: closed},
		{name: "last command interrupted", status: 130, stderr: closed},
		{name: "a warning is not a failure", status: 1, stderr: "Warning: something\r\n"},

		{name: "connection refused", status: 255, stderr: "ssh: connect to host 10.0.0.5 port 22: Connection refused\r\n",
			want: "ssh: connect to host 10.0.0.5 port 22: Connection refused"},
		{name: "last line of several", status: 255, stderr: "Authorized use only\r\nops@10.0.0.5: Permission denied (publickey).\r\n\r\n",
			want: "ops@10.0.0.5: Permission denied (publickey)."},
		{name: "no newline at the end", status: 255, stderr: "one\ntwo", want: "two"},
		{name: "control characters", status: 255, stderr: "\x1b[31mssh:\x1b[0m bad\x07 thing\u009b\x1b]0;title\x07\r\n", want: "ssh: bad thing"},
		{name: "far more than is kept", status: 255, stderr: strings.Repeat("debug1: noise\r\n", 2000) + "Host key verification failed.\r\n",
			want: "Host key verification failed."},
		{name: "nothing said", status: 255, want: "ssh exited with status 255"},
		{name: "only blank lines", status: 255, stderr: "\r\n \r\n", want: "ssh exited with status 255"},

		// Status 255 is also what a remote command that exits 255 gives. ssh says
		// the connection closed when a session ran and ended.
		{name: "last command exited 255", status: 255, stderr: closed},
		{name: "the same over a shared connection", status: 255, stderr: "Shared connection to 10.0.0.5 closed.\r\n"},
		{name: "what was said before the session is no reason", status: 255,
			stderr: "Authorized use only\r\nWarning: Permanently added '10.0.0.5' (ED25519) to the list of known hosts.\r\n" + closed},
		{name: "left with the ~. escape", status: 255, stderr: "~.\r\n" + closed},
		{name: "server went away", status: 255, stderr: "Authorized use only\r\nConnection to 10.0.0.5 closed by remote host.\r\n" + closed,
			want: "Connection to 10.0.0.5 closed by remote host."},
		{name: "network went away", status: 255, stderr: "Read from remote host 10.0.0.5: Connection reset by peer\r\n" + closed,
			want: "Read from remote host 10.0.0.5: Connection reset by peer"},
		{name: "server stopped answering", status: 255, stderr: "Timeout, server 10.0.0.5 not responding.\r\n",
			want: "Timeout, server 10.0.0.5 not responding."},

		// With a jump host, ssh's last words are only that the connection it was
		// given ended. Why is what the ssh to the jump host said before that.
		{name: "jump host refused", status: 255,
			stderr: "ssh: connect to host bastion port 22: Connection refused\r\nkex_exchange_identification: Connection closed by remote host\r\nConnection closed by UNKNOWN port 65535\r\n",
			want:   "ssh: connect to host bastion port 22: Connection refused"},
		{name: "node refused the jump host", status: 255,
			stderr: "channel 0: open failed: connect failed: No route to host\r\nstdio forwarding failed\r\nConnection closed by UNKNOWN port 65535\r\n",
			want:   "channel 0: open failed: connect failed: No route to host"},
		{name: "jump host gave no reason", status: 255, stderr: "Connection closed by UNKNOWN port 65535\r\n",
			want: "Connection closed by UNKNOWN port 65535"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(fakeStatus, strconv.Itoa(c.status))
			t.Setenv(fakeStderr, c.stderr)
			err := run(t, fake(t, "exit"), runLimit)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("status %d: Run reports %q, want %q", c.status, got, c.want)
			}
		})
	}
}

func TestRunInterrupted(t *testing.T) {
	if err := run(t, fake(t, "interrupted"), runLimit); err == nil || err.Error() != "cancelled" {
		t.Errorf("Ctrl+C while connecting: Run = %v, want cancelled", err)
	}
	if runtime.GOOS == "windows" {
		return // no other signal ends a process there
	}
	if err := run(t, fake(t, "killed"), runLimit); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Errorf("ssh killed: Run = %v, want an error saying so", err)
	}
}

// onText passes everything on to buf and calls seen the first time text shows up.
type onText struct {
	buf  bytes.Buffer
	text string
	seen func()
	once sync.Once
}

func (w *onText) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if strings.Contains(w.buf.String(), w.text) {
		w.once.Do(w.seen)
	}
	return n, err
}

// TestRunShowsSSHsOwnMessagesLive answers ssh's first message only once it has been
// shown, so a Run that held messages back until ssh is done would never end.
func TestRunShowsSSHsOwnMessagesLive(t *testing.T) {
	c := fake(t, "chatty")
	in, answer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer answer.Close()
	shown := &onText{text: "first message", seen: func() { answer.Close() }}
	c.SetStdin(in)
	c.SetStderr(shown)
	if err := run(t, c, runLimit); err != nil {
		t.Fatal(err)
	}
	var want strings.Builder
	want.WriteString("first message\r\n")
	for i := range 2000 {
		fmt.Fprintf(&want, "message %d\r\n", i)
	}
	if got := shown.buf.String(); got != want.String() {
		t.Errorf("%d bytes of ssh's messages were shown, want all %d", len(got), want.Len())
	}
}

// TestRunReturnsWhileAChildHoldsStderr is ssh with ControlPersist: a master stays
// in the background, and in some releases with the session's stderr still open.
// The session is over when ssh is, not when the master is.
func TestRunReturnsWhileAChildHoldsStderr(t *testing.T) {
	const refused = "ssh: connect to host 10.0.0.5 port 22: Connection refused"
	for status, want := range map[int]string{0: "", 255: refused} {
		c := fake(t, "leave a child")
		t.Setenv(fakeStatus, strconv.Itoa(status))
		t.Setenv(fakeStderr, refused+"\r\n")
		out := tempFile(t)
		c.SetStdout(out)
		err := run(t, c, 5*time.Second)

		_, pid, _ := strings.Cut(contents(t, out), "child=")
		pid, _, _ = strings.Cut(pid, "\n")
		id, convErr := strconv.Atoi(strings.TrimSpace(pid))
		if convErr != nil {
			t.Fatalf("status %d: no child was left behind: %q", status, contents(t, out))
		}
		child, findErr := os.FindProcess(id)
		if findErr != nil {
			t.Fatalf("status %d: the child was gone already: %v", status, findErr)
		}
		if killErr := child.Kill(); killErr != nil {
			t.Errorf("status %d: the child was gone already, so nothing held stderr: %v", status, killErr)
		}
		_, _ = child.Wait() // Windows only: it frees the test binary for deletion

		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("status %d: Run reports %q, want %q", status, got, want)
		}
	}
}

// TestTailIsBounded pins that a session of days does not collect days of messages,
// however they are cut into writes.
func TestTailIsBounded(t *testing.T) {
	all := strings.Repeat("0123456789", tailSize)
	for _, size := range []int{1, 7, tailSize - 1, tailSize, len(all)} {
		var got tail
		for rest := all; rest != ""; {
			n := min(size, len(rest))
			if w, err := got.Write([]byte(rest[:n])); w != n || err != nil {
				t.Fatalf("Write of %d bytes = (%d, %v)", n, w, err)
			}
			rest = rest[n:]
		}
		if string(got) != all[len(all)-tailSize:] {
			t.Errorf("in writes of %d: kept %d bytes, want the last %d", size, len(got), tailSize)
		}
	}
}

func TestRunWithoutSSH(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing on it, the real ssh included
	c := New("node.invalid")
	var out bytes.Buffer
	c.SetStdout(&out)
	err := run(t, c, runLimit)
	if err == nil || !strings.Contains(err.Error(), "ssh is not installed or not on PATH") {
		t.Errorf("Run = %v, want it to say that ssh is missing", err)
	}
	if out.Len() > 0 {
		t.Errorf("the screen was touched for a session that cannot start: %q", out.String())
	}
}
