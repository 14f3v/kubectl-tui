package nodessh

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/14f3v/kubectl-tui/internal/action/execshell"
)

// Cmd is a tea.ExecCommand that runs the user's ssh. Bubble Tea releases the
// terminal, wires Set{Stdin,Stdout,Stderr}, calls Run, and restores the terminal
// afterward.
type Cmd struct {
	dest    string
	program string // looked up on PATH

	in  io.Reader
	out io.Writer
	err io.Writer
}

// New builds the session as a tea.ExecCommand. dest is what Config.Find or Dest
// returned.
func New(dest string) *Cmd { return &Cmd{dest: dest, program: "ssh"} }

func (c *Cmd) SetStdin(r io.Reader)  { c.in = r }
func (c *Cmd) SetStdout(w io.Writer) { c.out = w }
func (c *Cmd) SetStderr(w io.Writer) { c.err = w }

// stderrWait is how long Run waits for the rest of stderr once ssh has exited. All
// ssh wrote is in the pipe by then, so this only ever runs out when something else
// holds the other end (see Run).
const stderrWait = 250 * time.Millisecond

// Run runs ssh and blocks until it exits. It returns an error only when ssh itself
// failed, not when the last command on the node did.
func (c *Cmd) Run() error {
	program, err := exec.LookPath(c.program)
	if err != nil {
		return errors.New("ssh is not installed or not on PATH")
	}

	in := c.in
	if in == nil {
		in = os.Stdin
	}
	out := c.out
	if out == nil {
		out = os.Stdout
	}
	stderr := c.err
	if stderr == nil {
		stderr = os.Stderr
	}

	restore := execshell.Handoff(out, "⏳ connecting to "+c.dest+"…  (ctrl+c to cancel)")
	defer restore()

	// The -- keeps any destination from being read as an option.
	cmd := exec.Command(program, "--", c.dest)
	// The terminal itself, never a pipe: ssh asks for a pty and follows the window's
	// size only on a terminal, and a copy into a pipe would still be reading, and
	// swallow the next key, when Bubble Tea takes the terminal back.
	cmd.Stdin, cmd.Stdout = in, out
	// stderr does go through a pipe, to be shown and also remembered for the error.
	// ssh asks its questions on the terminal directly, so none of them is held up.
	var said tail
	cmd.Stderr = io.MultiWriter(&said, stderr)
	// With ControlPersist ssh leaves a master in the background, and in some releases
	// it still holds stderr, so the pipe does not end when the session does. Stop
	// reading then rather than wait for the master, which may stay for hours.
	cmd.WaitDelay = stderrWait

	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil || errors.Is(err, exec.ErrWaitDelay): // ErrWaitDelay: exited 0, see above
		return nil
	case !errors.As(err, &exit):
		return fmt.Errorf("ssh: %w", err)
	case interrupted(exit.ProcessState):
		return errCancelled
	case !exit.Exited():
		return fmt.Errorf("ssh did not finish: %w", err)
	case exit.ExitCode() < sshFailed:
		return nil // the status of the last remote command
	}
	return failure(string(said), exit.ExitCode())
}

// sshFailed is the status ssh exits with when it fails itself. Every lower one is
// the remote command's; a higher one, which only Windows has, is a crash of ssh.
const sshFailed = 255

// interrupted reports whether ssh was ended by Ctrl+C. That is a signal only until
// the session is up: from then on the terminal is raw and ^C goes to the node.
func interrupted(p *os.ProcessState) bool {
	if runtime.GOOS == "windows" {
		return uint32(p.ExitCode()) == 0xC000013A // STATUS_CONTROL_C_EXIT
	}
	status, ok := p.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGINT
}

// failure turns what ssh said before it exited with status into the error to report:
// its last line that gives a reason. It is nil when a session ran and ended, since
// the status is then a remote command's that happened to be 255 too.
func failure(said string, status int) error {
	lines := strings.FieldsFunc(said, func(r rune) bool { return r == '\n' || r == '\r' })
	ended := false // a session ran, and ended after the line being looked at
	last := ""     // the last line that is there but gives no reason
	for i := len(lines) - 1; i >= 0; i-- {
		line := printable(lines[i])
		switch {
		case line == "":
		case strings.HasSuffix(line, " closed.") &&
			(strings.HasPrefix(line, "Connection to ") || strings.HasPrefix(line, "Shared connection to ")):
			ended = true
		case ended:
			// ssh says why right before it says that the connection closed, and only
			// when it was not the session that ended it. Anything else is from before
			// the session: the server's banner, or a warning.
			if strings.Contains(line, "closed by remote host") || strings.HasPrefix(line, "Read from remote host ") {
				return errors.New(line)
			}
			return nil
		case aboutProxy(line):
			if last == "" {
				last = line
			}
		default:
			return errors.New(line)
		}
	}
	switch {
	case ended:
		return nil
	case last != "":
		return errors.New(last)
	}
	return fmt.Errorf("ssh exited with status %d", status)
}

// aboutProxy reports whether line only says that the connection through a jump host
// ended. The reason is in what the ssh to the jump host said before it.
func aboutProxy(line string) bool {
	return strings.HasSuffix(line, " by UNKNOWN port 65535") ||
		strings.HasPrefix(line, "kex_exchange_identification: ") ||
		line == "stdio forwarding failed"
}

// printable drops escape sequences and control characters from a line of ssh's: a
// server's banner is among them, and the result is drawn in the TUI.
func printable(line string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(line)))
}

// tail is a writer that keeps the end of what is written to it. A session can last
// for days, and only ssh's last lines matter.
type tail []byte

const tailSize = 4 << 10

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if over := len(*t) - tailSize; over > 0 {
		*t = append((*t)[:0], (*t)[over:]...)
	}
	return len(p), nil
}
