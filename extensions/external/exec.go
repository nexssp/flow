package external

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/extensions/external/internal/support"
)

const outputCaptureMaxBytes = support.OutputCaptureMaxBytes

const execWaitDelay = 2 * time.Second

type outputCapture = support.OutputCapture

type ExecRequest struct {
	Cmd     string   `json:"cmd"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Input   any      `json:"input"`
}

// Exec runs cmd through the platform shell, or executes cmd directly with args
// when an argument array is supplied.
var Exec = action.New("external.exec", func(ctx context.Context, req ExecRequest) (ExecResult, error) {
	command := req.Cmd
	if command == "" {
		command = req.Command
	}
	if command == "" {
		return ExecResult{}, xerr.BadRequest("exec: 'cmd' parameter is required")
	}

	var cmd *exec.Cmd
	if req.Args != nil {
		cmd = exec.CommandContext(ctx, command, req.Args...)
	} else {
		cmd = shellCommand(ctx, command)
	}
	cmd.WaitDelay = execWaitDelay
	configureExecProcess(cmd)

	if req.Input != nil {
		cmd.Stdin = bytes.NewReader(support.InputBytes(req.Input))
	}

	var stdout, stderr outputCapture
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	result := ExecResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: 0,
		OK:       runErr == nil,
		Output:   support.DecodeJSON(stdout.String()),
	}

	if runErr == nil {
		if stdout.Truncated() || stderr.Truncated() {
			return result, support.OutputTruncatedError("exec", stdout.Truncated(), stderr.Truncated())
		}
		return result, nil
	}

	var exitErr *exec.ExitError
	isExitError := asExitError(runErr, &exitErr)
	if isExitError {
		result.ExitCode = exitErr.ExitCode()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, ctxErr
	}
	if errors.Is(runErr, exec.ErrWaitDelay) {
		return result, xerr.Internal(fmt.Sprintf(
			"exec %q: process exited but stdout/stderr pipes remained open after %s; a descendant may still be running",
			command, execWaitDelay))
	}
	if !isExitError {
		return result, xerr.Internal("exec " + command + ": " + runErr.Error())
	}

	truncation := ""
	if stdout.Truncated() || stderr.Truncated() {
		truncation = "; " + support.OutputTruncatedError("exec", stdout.Truncated(), stderr.Truncated()).Error()
	}
	return result, xerr.Internal(fmt.Sprintf(
		"exec %q failed with exit code %d: %s%s",
		command, result.ExitCode, strings.TrimSpace(result.Stderr), truncation))
}).
	Description("Execute external shell/CLI command").
	Tag("external", "exec", "os").
	Build()

func asExitError(err error, target **exec.ExitError) bool {
	exitErr := &exec.ExitError{}
	if errors.As(err, &exitErr) {
		*target = exitErr
		return true
	}
	return false
}
