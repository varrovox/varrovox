//go:build unix

package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// lockAlignmentFile acquires an exclusive advisory flock on `<outDir>/.alignment.lock`
// so concurrent Go remote commits and Python local renders never clobber alignment.json.
func lockAlignmentFile(outDir string) (func(), error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(outDir, ".alignment.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// setProcessGroup isolates the Python worker in its own process group so a terminal
// Ctrl+C (SIGINT to the foreground group) hits varrovox-server first rather than killing
// the worker asynchronously before Go can checkpoint and pause active jobs.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup terminates the worker and any child processes (such as ffmpeg).
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
