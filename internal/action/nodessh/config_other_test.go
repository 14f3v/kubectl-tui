//go:build !windows

package nodessh

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestLoadConfigSkipsPipes covers an `Include *`, which names everything in
// ~/.ssh. Opening a pipe nobody writes to never returns, and neither would the
// key that asked for the session.
func TestLoadConfigSkipsPipes(t *testing.T) {
	home := writeHome(t, map[string]string{"config": "Include *.d\nHost dc-n03\n  HostName 10.0.0.5\n"})
	if err := syscall.Mkfifo(filepath.Join(home, ".ssh", "pipe.d"), 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	loaded := make(chan *Config, 1)
	go func() { loaded <- LoadConfig(home) }()
	select {
	case c := <-loaded:
		if got := c.Find("worker-1", []string{"10.0.0.5"}); got != (Match{Dest: "dc-n03"}) {
			t.Errorf("Find = %+v, want dc-n03", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LoadConfig is stuck on the pipe")
	}
}
