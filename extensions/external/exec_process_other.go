//go:build !unix

package external

import "os/exec"

// WaitDelay bounds pipe draining on non-Unix systems, but descendant processes
// are not explicitly terminated as they are by the Unix process-group path.
func configureExecProcess(_ *exec.Cmd) {}
