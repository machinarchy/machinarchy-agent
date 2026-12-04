package ephemeral

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// fallbackPath follows the session's PATH, as the shell runner did.
const fallbackPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// Exit codes a shell would use.
const (
	exitCancelled     = 130
	exitNotExecutable = 126
	exitNotFound      = 127
	exitSignalBase    = 128
)

// drainWait bounds how long output is read after the program has exited, in
// case a background process it started keeps the pipes open.
const drainWait = 2 * time.Second

type program struct {
	argv []string
	env  []string
	dir  string
	// stdout and stderr: an *os.File is handed to the program; any other
	// writer is fed from a pipe.
	stdout, stderr io.Writer
	timeout        time.Duration
	killGrace      time.Duration
	// stop cancels the program.
	stop      <-chan struct{}
	started   func(pid int)
	timingOut func()
}

type result struct {
	exitCode            int
	timedOut, cancelled bool
}

// programEnv returns env with the fallback directories appended to PATH, and
// that PATH.
func programEnv(env []string) ([]string, string) {
	path := fallbackPath
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			if value != "" {
				path = value + ":" + fallbackPath
			}
			continue
		}
		out = append(out, entry)
	}
	return append(out, "PATH="+path), path
}

// lookPath finds a name without "/" in the absolute directories of path.
// Relative and empty entries are skipped.
func lookPath(name, path string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	found := fs.ErrNotExist
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
		found = fs.ErrPermission
	}
	return "", found
}

// startFailure reports a program that could not be started as a failed run.
func startFailure(stderr io.Writer, err error) result {
	code, reason := exitNotExecutable, "cannot be executed"
	if errors.Is(err, fs.ErrNotExist) {
		code, reason = exitNotFound, "not found"
	}
	// argv is not repeated: the caller knows what it asked for.
	_, _ = io.WriteString(stderr, "machinarchy-agent: program "+reason+"\n") //nolint:errcheck // best effort message in the program output
	return result{exitCode: code}
}

// runProgram passes argv to execve, without a shell, in a new process group
// and waits for it. On timeout or stop the group gets TERM, then KILL.
func runProgram(p program) result {
	select {
	case <-p.stop:
		return result{exitCode: exitCancelled, cancelled: true}
	default:
	}
	env, path := programEnv(p.env)
	resolved, err := lookPath(p.argv[0], path)
	if err != nil {
		return startFailure(p.stderr, err)
	}
	// Stdin is nil: the program reads /dev/null.
	cmd := &exec.Cmd{Path: resolved, Args: p.argv, Env: env, Dir: p.dir, SysProcAttr: &syscall.SysProcAttr{Setpgid: true}}
	var readers, writers []*os.File
	copied := make(chan struct{}, 2)
	pipes := 0
	attach := func(target io.Writer) (*os.File, error) {
		if file, ok := target.(*os.File); ok {
			return file, nil
		}
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		readers, writers = append(readers, reader), append(writers, writer)
		pipes++
		go func() {
			_, _ = io.Copy(target, reader) //nolint:errcheck // closing the pipe ends the copy
			copied <- struct{}{}
		}()
		return writer, nil
	}
	closeAll := func(files []*os.File) {
		for _, file := range files {
			_ = file.Close()
		}
	}
	defer func() { closeAll(readers) }()
	stdout, err := attach(p.stdout)
	if err == nil {
		var stderr *os.File
		if stderr, err = attach(p.stderr); err == nil {
			cmd.Stdout, cmd.Stderr = stdout, stderr
			err = cmd.Start()
		}
	}
	closeAll(writers)
	if err != nil {
		for range pipes {
			<-copied
		}
		return startFailure(p.stderr, err)
	}
	group := cmd.Process.Pid
	if p.started != nil {
		p.started(group)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait() //nolint:errcheck // the exit status is read elsewhere or not needed
		close(exited)
	}()
	var out result
	timer := time.NewTimer(p.timeout)
	defer timer.Stop()
	select {
	case <-exited:
	case <-p.stop:
		out.cancelled = true
		terminate(group, p.killGrace)
	case <-timer.C:
		out.timedOut = true
		if p.timingOut != nil {
			p.timingOut()
		}
		terminate(group, p.killGrace)
	}
	<-exited
	drain, stopping := time.After(drainWait), p.stop
	if out.cancelled {
		stopping = nil // already acted on
	}
	for pipes > 0 {
		select {
		case <-copied:
			pipes--
		case <-stopping:
			stopping = nil
			terminate(group, p.killGrace)
		case <-drain:
			closeAll(readers) // unblocks the copies
		}
	}
	out.exitCode = exitNotExecutable
	if cmd.ProcessState == nil {
		return out
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
		if status.Signaled() {
			out.exitCode = exitSignalBase + int(status.Signal())
		} else {
			out.exitCode = status.ExitStatus()
		}
	}
	return out
}

// terminate sends TERM to the process group and KILL if any member is left
// after grace.
func terminate(group int, grace time.Duration) {
	if group <= 1 {
		return
	}
	_ = syscall.Kill(-group, syscall.SIGTERM) //nolint:errcheck // the group may be gone already
	deadline := time.After(grace)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline:
			_ = syscall.Kill(-group, syscall.SIGKILL) //nolint:errcheck // the group may be gone already
			return
		case <-tick.C:
			if errors.Is(syscall.Kill(-group, 0), syscall.ESRCH) {
				return
			}
		}
	}
}
