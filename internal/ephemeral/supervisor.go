package ephemeral

import (
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

const cancelPoll = 200 * time.Millisecond

// validTargetDir accepts only ROOT/exec/ops/OPERATION/TARGET.
func validTargetDir(target string) bool {
	operation := filepath.Dir(target)
	ops := filepath.Dir(operation)
	return filepath.IsAbs(target) && filepath.Clean(target) == target &&
		agentv1.ValidIdentifier(filepath.Base(target)) && agentv1.ValidIdentifier(filepath.Base(operation)) &&
		filepath.Base(ops) == "ops" && filepath.Base(filepath.Dir(ops)) == "exec"
}

// Supervise runs the one program of a detached target to its end
// (`machinarchy-agent exec --supervise DIR`, started by a launch). Taking the
// spec is atomic, so a target is run at most once, ever.
func Supervise(target string) int {
	syscall.Umask(0o077)
	// Caught, not ignored, so the program keeps the default.
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	defer signal.Stop(hangup)
	if !validTargetDir(target) {
		return ExitUsage
	}
	path := func(name string) string { return filepath.Join(target, name) }
	if err := os.Rename(path(fileSpec), path(fileClaimed)); err != nil {
		return ExitNoReply
	}
	alive, err := lockFile(path(fileAliveLock), true)
	if err != nil {
		return ExitNoReply
	}
	defer func() { _ = alive.Close() }()
	var spec targetSpec
	var meta targetMeta
	specErr := readJSON(path(fileClaimed), &spec)
	_ = os.Remove(path(fileClaimed)) // argv and the environment are not kept
	if readJSON(path(fileMeta), &meta) != nil {
		return ExitNoReply
	}
	if writeAtomic(path(fileStarted), []byte(strconv.Itoa(os.Getpid())+"\n")) != nil {
		return ExitNoReply
	}
	run := result{exitCode: exitNotExecutable}
	if specErr == nil && len(spec.Argv) > 0 {
		run = superviseProgram(path, spec)
	}
	// The log comes first, so a reader that sees the exit status sees it too.
	dir := &stateDir{path: filepath.Dir(filepath.Dir(filepath.Dir(target)))}
	dir.logTask(time.Now(), meta.Task, meta.OperationID,
		outcome(run.exitCode, exists(path(fileTimedOut)), exists(path(fileCancelled))))
	if writeAtomic(path(fileExit), []byte(strconv.Itoa(run.exitCode)+"\n")) != nil {
		return ExitNoReply
	}
	return ExitReplied
}

func superviseProgram(path func(string) string, spec targetSpec) result {
	open := func(name string) (*os.File, error) {
		return os.OpenFile(path(name), os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	}
	stdout, err := open(fileStdout)
	if err != nil {
		return result{exitCode: exitNotExecutable}
	}
	defer func() { _ = stdout.Close() }()
	stderr, err := open(fileStderr)
	if err != nil {
		return result{exitCode: exitNotExecutable}
	}
	defer func() { _ = stderr.Close() }()
	toStrings := func(values [][]byte) []string {
		out := make([]string, len(values))
		for i, value := range values {
			out[i] = string(value)
		}
		return out
	}
	stop, quit := make(chan struct{}), make(chan struct{})
	defer close(quit)
	if exists(path(fileCancelled)) {
		close(stop) // cancelled before the start
	} else {
		go func() {
			tick := time.NewTicker(cancelPoll)
			defer tick.Stop()
			for {
				select {
				case <-quit:
					return
				case <-tick.C:
					if exists(path(fileCancelled)) {
						close(stop)
						return
					}
				}
			}
		}()
	}
	// The output cap is a file size limit, inherited by the program. Everything
	// the supervisor writes itself is far smaller. When the session's hard
	// limit is already lower, that one stays.
	limit := uint64(max(spec.MaxFileBytes, agentv1.MinExecOutputFileBytes))              //nolint:gosec // G115: positive
	_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: limit, Max: limit}) //nolint:errcheck // a lower hard limit already caps the files
	return runProgram(program{
		argv: toStrings(spec.Argv), env: toStrings(spec.Env), dir: string(spec.Dir), stdout: stdout, stderr: stderr,
		timeout:   time.Duration(spec.TimeoutSeconds) * time.Second,
		killGrace: time.Duration(spec.KillGraceMillis) * time.Millisecond,
		stop:      stop,
		started: func(pid int) {
			_ = writeJSON(path(fileChild), childRecord{PID: pid, Start: processStart(pid), Boot: bootID()}) //nolint:errcheck // without it an orphan is not signalled
		},
		timingOut: func() { _ = os.WriteFile(path(fileTimedOut), nil, 0o600) }, //nolint:errcheck // a lost marker only hides the timeout flag
	})
}
