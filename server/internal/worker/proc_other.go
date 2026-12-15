//go:build !unix

package worker

import "os/exec"

func lockAlignmentFile(outDir string) (func(), error) {
	return func() {}, nil
}

func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
