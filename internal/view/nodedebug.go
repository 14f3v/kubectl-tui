package view

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/14f3v/kubectl-tui/internal/action/debug"
	"github.com/14f3v/kubectl-tui/internal/action/execshell"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/msg"
)

// nodeDebug opens a shell in a privileged host-namespace pod on the node: a way in
// without SSH. The prompt for the image is also the confirmation, and opens with an
// image that the node most likely can start.
func nodeDebug(d Deps, node string) tea.Cmd {
	if d.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	sess := d.Session
	return func() tea.Msg {
		return WaitRequest{
			Title: "Node debug " + node,
			Text:  "Looking for an image to start from…",
			Run: func(ctx context.Context) tea.Msg {
				image, onNode := debug.ShellImage(ctx, sess.CS, node)
				have := "The node has to pull this image"
				if onNode {
					have = "The node already has this image"
				}
				return PromptRequest{
					Title: "Node debug " + node,
					Label: "Launches a privileged pod on the node, with the host's files at /host. " +
						have + ", and any other with a shell will do",
					Initial: image,
					OneLine: true,
					Validate: func(v string) error {
						if strings.TrimSpace(v) == "" {
							return errors.New("an image is needed")
						}
						return nil
					},
					Action: func(v string) tea.Msg { return launchNodeDebug(sess, node, strings.TrimSpace(v)) },
				}
			},
		}
	}
}

// launchNodeDebug starts the pod and execs into it once it runs.
func launchNodeDebug(sess *k8s.Session, node, image string) WaitRequest {
	return WaitRequest{
		Title: "Node debug " + node,
		Text:  "Starting a pod with " + image + "…",
		Run: func(ctx context.Context) tea.Msg {
			ns, pod, err := debug.CreateNodeDebug(ctx, sess.CS, node, image)
			if err != nil {
				return nodeDebugFailure(ctx, ns, pod, image, err)
			}
			return ExecRequest{
				Label:   "node-debug",
				Command: execshell.New(sess.RestCfg, sess.CS, ns, pod, "debugger", nil),
				// The pod is privileged and holds the host root, so it must not outlive
				// the shell. After runs once the terminal is restored, on both the clean
				// and the failed exit.
				After: func(execErr error) tea.Msg {
					if derr := debug.DeletePod(sess.Context(), sess.CS, ns, pod); derr != nil {
						return msg.Toast{Text: "node debug: " + derr.Error(), Level: msg.LevelError}
					}
					if execErr != nil {
						return msg.Toast{Text: "node debug: " + execErr.Error(), Level: msg.LevelWarn}
					}
					return msg.Toast{Text: "removed debug pod " + ns + "/" + pod, Level: msg.LevelSuccess}
				},
			}
		},
	}
}

// nodeDebugFailure reports a pod that did not start. CreateNodeDebug has removed it,
// unless it may still be pulling or could not be removed: then its name comes first,
// since a toast is one line cut at the screen's edge.
func nodeDebugFailure(ctx context.Context, ns, pod, image string, err error) msg.Toast {
	left := errors.Is(err, debug.ErrNotRemoved) || errors.Is(err, debug.ErrWaitTimeout)
	switch {
	case left:
		return msg.Toast{Text: "node debug: pod " + ns + "/" + pod + " is still there: " + err.Error(), Level: msg.LevelError}
	case ctx.Err() != nil:
		return msg.Toast{Text: "node debug: cancelled", Level: msg.LevelInfo}
	}
	return msg.Toast{Text: "node debug: " + err.Error() + ": " + image, Level: msg.LevelError}
}
