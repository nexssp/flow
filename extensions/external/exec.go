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

// Exec runs cmd through the platform shell, or executes cmd directly with args
// when an argument array is supplied.
var Exec = action.New("external.exec", func(ctx context.Context, in map[string]any) (ExecResult, error) {
	command := readStringField(in, "cmd", "command")
	if command == "" {
		return ExecResult{}, xerr.BadRequest("exec: 'cmd' parameter is required")
	}

	var cmd *exec.Cmd
	if rawArgs, ok := in["args"]; ok {
		args, ok := readStringArgs(rawArgs)
		if !ok {
			return ExecResult{}, xerr.BadRequest("exec: 'args' parameter must be an array of strings")
		}
		cmd = exec.CommandContext(ctx, command, args...)
	} else {
		cmd = shellCommand(ctx, command)
	}
	cmd.WaitDelay = execWaitDelay
	configureExecProcess(cmd)

	if input, ok := in["input"]; ok && input != nil {
		cmd.Stdin = bytes.NewReader(inputBytes(input))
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
		Output:   decodeJSON(stdout.String()),
	}

	if runErr == nil {
		if stdout.Truncated() || stderr.Truncated() {
			return result, outputTruncatedError("exec", stdout.Truncated(), stderr.Truncated())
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
		truncation = "; " + outputTruncatedError("exec", stdout.Truncated(), stderr.Truncated()).Error()
	}
	return result, xerr.Internal(fmt.Sprintf(
		"exec %q failed with exit code %d: %s%s",
		command, result.ExitCode, strings.TrimSpace(result.Stderr), truncation))
}).
	Description("Execute external shell/CLI command").
	Tag("external", "exec", "os").
	Build()

func outputTruncatedError(kind string, stdout, stderr bool) error {
	return support.OutputTruncatedError(kind, stdout, stderr)
}

func inputBytes(input any) []byte { return support.InputBytes(input) }

func decodeJSON(s string) any { return support.DecodeJSON(s) }

func readStringField(in map[string]any, keys ...string) string {
	return support.ReadStringField(in, keys...)
}

func readStringArgs(value any) ([]string, bool) {
	switch args := value.(type) {
	case []string:
		return args, true
	case []any:
		out := make([]string, len(args))
		for i, arg := range args {
			text, ok := arg.(string)
			if !ok {
				return nil, false
			}
			out[i] = text
		}
		return out, true
	default:
		return nil, false
	}
}

func asExitError(err error, target **exec.ExitError) bool {
	exitErr := &exec.ExitError{}
	if errors.As(err, &exitErr) {
		*target = exitErr
		return true
	}
	return false
}
