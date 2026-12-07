//go:build unix

package external

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
)

func TestExec_CancellationKillsDescendantHoldingOutputPipe(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh is unavailable: %v", err)
	}
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skipf("sleep is unavailable: %v", err)
	}

	pidFile := filepath.Join(t.TempDir(), "child.pid")
	quotedPIDFile := "'" + strings.ReplaceAll(pidFile, "'", "'\\''") + "'"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := action.InvokeAny(ctx, Exec, map[string]any{
			"cmd": "sleep 30 & echo $! > " + quotedPIDFile + "; wait",
		})
		done <- err
	}()

	var childPID int
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	startDeadline := time.NewTimer(5 * time.Second)
	defer startDeadline.Stop()
	for childPID == 0 {
		if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
			parsedPID, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr != nil || parsedPID <= 0 {
				t.Fatalf("parse child PID %q: %v", strings.TrimSpace(string(data)), parseErr)
			}
			childPID = parsedPID
		} else if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read child PID file: %v", err)
		}
		if childPID != 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("command exited before starting its child: %v", err)
		case <-ticker.C:
		case <-startDeadline.C:
			t.Fatal("command did not start its child")
		}
	}
	defer func() { _ = syscall.Kill(childPID, syscall.SIGKILL) }()

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("external exec error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("external exec did not return after cancellation")
	}

	goneDeadline := time.NewTimer(2 * time.Second)
	defer goneDeadline.Stop()
	for {
		procStat := "/proc/" + strconv.Itoa(childPID) + "/stat"
		if data, statErr := os.ReadFile(procStat); statErr == nil {
			status := string(data)
			if _, remainder, ok := strings.CutLast(status, ")"); ok {
				fields := strings.Fields(remainder)
				if len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X") {
					return
				}
			}
		}
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if err != nil && !errors.Is(err, syscall.EPERM) {
			t.Fatalf("check child process: %v", err)
		}
		select {
		case <-ticker.C:
		case <-goneDeadline.C:
			t.Fatalf("descendant process %d survived command cancellation", childPID)
		}
	}
}

func TestExec_WaitDelayReportsDescendantHoldingOutputPipe(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh is unavailable: %v", err)
	}
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skipf("sleep is unavailable: %v", err)
	}

	pidFile := filepath.Join(t.TempDir(), "child.pid")
	quotedPIDFile := "'" + strings.ReplaceAll(pidFile, "'", "'\\''") + "'"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := action.InvokeAny(ctx, Exec, map[string]any{
		"cmd": "sleep 30 & echo $! > " + quotedPIDFile,
	})
	data, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read child PID file: %v (exec error: %v)", readErr, err)
	}
	childPID, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if parseErr != nil || childPID <= 0 {
		t.Fatalf("parse child PID %q: %v", strings.TrimSpace(string(data)), parseErr)
	}
	defer func() { _ = syscall.Kill(childPID, syscall.SIGKILL) }()
	if err == nil || !strings.Contains(err.Error(), "stdout/stderr pipes remained open after 2s") {
		t.Fatalf("exec error = %v, want explicit WaitDelay pipe error", err)
	}
}
