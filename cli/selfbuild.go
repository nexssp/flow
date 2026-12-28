package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func selfBuildLinkerFlags(version, commit, builtAt string) string {
	return fmt.Sprintf(
		"-s -w -X github.com/nexssp/flow/cli.Version=%s -X github.com/nexssp/flow/cli.Commit=%s -X github.com/nexssp/flow/cli.BuiltAt=%s -X github.com/nexssp/flow/builder.Version=%s -X github.com/nexssp/flow/builder.Commit=%s -X github.com/nexssp/flow/builder.BuiltAt=%s",
		version, commit, builtAt, version, commit, builtAt,
	)
}

// goInstallTarget returns the path Go uses for `go install` on the
// current platform: $GOBIN, or $GOPATH/bin, with .exe on Windows.
func goInstallTarget(ctx context.Context, name string) string {
	bin := os.Getenv("GOBIN")
	if bin == "" {
		gopath := os.Getenv("GOPATH")
		if gopath == "" {
			out, err := exec.CommandContext(ctx, "go", "env", "GOPATH").Output()
			if err == nil {
				gopath = strings.TrimSpace(string(out))
			}
		}
		if gopath != "" {
			bin = filepath.Join(gopath, "bin")
		}
	}
	if bin == "" {
		bin = "."
	}
	if runtime.GOOS == windowsOS {
		name += ".exe"
	}
	return filepath.Join(bin, name)
}
