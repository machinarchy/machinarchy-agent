package providers

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	// maxProgramOutput bounds what is kept of a program's output.
	maxProgramOutput = 1 << 20
	// programWaitDelay bounds waiting for output held open by a process the
	// program left behind.
	programWaitDelay = 5 * time.Second
)

// packageEnv is the whole environment of a package tool.
var packageEnv = []string{
	"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	"HOME=/root",
	"LC_ALL=C",
	"DEBIAN_FRONTEND=noninteractive",
	// needrestart would restart other services, which no plan shows.
	"NEEDRESTART_MODE=l",
}

// umaskLock guards the process's file mode mask while a program starts.
var umaskLock sync.Mutex

// runProgram runs a package tool.
func runProgram(ctx context.Context, path string, args ...string) (programResult, error) {
	return runProgramEnv(ctx, packageEnv, path, args...)
}

// runProgramEnv runs a fixed program with a fixed environment and no input.
func runProgramEnv(ctx context.Context, env []string, path string, args ...string) (programResult, error) {
	command := exec.CommandContext(ctx, path, args...) //nolint:gosec // G204: fixed path; variable arguments are validated names or units systemd reported, after "--"
	command.Env, command.Dir = env, "/"
	command.WaitDelay = programWaitDelay
	output := &tail{max: maxProgramOutput}
	command.Stdout, command.Stderr = output, output
	err := startWithUmask(command, 0o022)
	if err == nil {
		err = command.Wait()
	}
	result := programResult{output: string(output.data), cut: output.cut}
	var exited *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return result, nil
	case errors.As(err, &exited) && exited.Exited():
		result.code = exited.ExitCode()
		return result, nil
	}
	return result, err
}

// startWithUmask: the service's mask (0077) would leave installed files that
// only root can read.
func startWithUmask(command *exec.Cmd, mask int) error {
	umaskLock.Lock()
	defer umaskLock.Unlock()
	previous := syscall.Umask(mask)
	defer syscall.Umask(previous)
	return command.Start()
}

// tail keeps the end of what is written to it.
type tail struct {
	max  int
	data []byte
	cut  bool
}

func (t *tail) Write(written []byte) (int, error) {
	t.data = append(t.data, written...)
	if excess := len(t.data) - t.max; excess > 0 {
		t.data = append(t.data[:0], t.data[excess:]...)
		t.cut = true
	}
	return len(written), nil
}
