package ephemeral

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// A run must stay stoppable when the ledger cannot take another entry
// (ADR-0006 §7 amendment).
func TestCancelWithoutALedgerEntry(t *testing.T) {
	for name, breakLedger := range map[string]func(t *testing.T, dir *stateDir){
		"full": func(t *testing.T, dir *stateDir) {
			expires := time.Now().Add(time.Minute)
			for i := range maxLedgerEntries {
				path := filepath.Join(dir.ledgerDir(), fmt.Sprintf("fill-%d", i))
				if err := errors.Join(os.WriteFile(path, nil, 0o600), os.Chtimes(path, expires, expires)); err != nil {
					t.Fatal(err)
				}
			}
		},
		// As on a read-only file system, no lock can be opened, also as root.
		"unwritable": func(t *testing.T, dir *stateDir) {
			for _, name := range []string{"ledger.lock", "ops.lock"} {
				lock := filepath.Join(dir.path, name)
				if err := errors.Join(os.Remove(lock), os.Mkdir(lock, 0o700)); err != nil {
					t.Fatal(err)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := setHome(t)
			send(t, seal(t, detached("sh", "-c", "exec sleep 30")))
			target := targetPath(home)
			waitFile(t, filepath.Join(target, fileStarted))
			recorded := seal(t, newRequest(agentv1.ExecActionStatus))
			send(t, recorded)
			dir, err := openStateDir("")
			if err != nil {
				t.Fatal(err)
			}
			breakLedger(t, dir)

			// Every other check still applies, and nothing else gets through.
			if reply := send(t, recorded); reply.Refusal == nil {
				t.Errorf("recorded command ID = %+v", reply)
			}
			expired := newRequest(agentv1.ExecActionCancel)
			expired.IssuedAt, expired.ExpiresAt = time.Now().Add(-time.Hour), time.Now().Add(-59*time.Minute)
			wantRefusal(t, "expired cancel", send(t, seal(t, expired)), agentv1.RefusalExpired)
			elsewhere := newRequest(agentv1.ExecActionCancel)
			elsewhere.HostID = "host-2"
			wantRefusal(t, "cancel for another host", send(t, seal(t, elsewhere)), agentv1.RefusalWrongTarget)
			for _, action := range []agentv1.ExecAction{agentv1.ExecActionStatus, agentv1.ExecActionCleanup} {
				if reply := send(t, seal(t, newRequest(action))); reply.Refusal == nil {
					t.Errorf("%s without a ledger entry = %+v", action, reply)
				}
			}
			if reply := send(t, seal(t, detached("true"))); reply.Refusal == nil {
				t.Errorf("launch without a ledger entry = %+v", reply)
			}
			if exists(filepath.Join(target, fileCancelled)) {
				t.Fatal("a refused request cancelled the run")
			}

			if got := act(t, agentv1.ExecActionCancel); got != agentv1.ExecAckSent {
				t.Fatalf("cancel = %q", got)
			}
			if got := waitFile(t, filepath.Join(target, fileExit)); got != "143\n" {
				t.Fatalf("exit = %q", got)
			}
		})
	}
}

// A cancel that was recorded stays refused as replayed when the ledger is full.
func TestRecordedCancelIsReplayedWithoutALedger(t *testing.T) {
	setHome(t)
	cancel := seal(t, newRequest(agentv1.ExecActionCancel))
	send(t, cancel)
	dir, err := openStateDir("")
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir.path, "ledger.lock")
	if err := errors.Join(os.Remove(lock), os.Mkdir(lock, 0o700)); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "recorded cancel", send(t, cancel), agentv1.RefusalReplayed)
}

// As on a full disk, the marker cannot be created.
func TestCancelStopsTheProgramWithoutAMarker(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("needs process identity (Linux) and a directory this user cannot write to (not root)")
	}
	home := setHome(t)
	send(t, seal(t, detached("sh", "-c", "exec sleep 30")))
	target := targetPath(home)
	var child childRecord
	eventually(t, "child record", func() bool { return readJSON(filepath.Join(target, fileChild), &child) == nil })
	t.Cleanup(func() {
		_ = syscall.Kill(-child.PID, syscall.SIGKILL)
		_ = os.Chmod(target, 0o700)
		eventually(t, "the supervisor", func() bool { return !lockHeld(filepath.Join(target, fileAliveLock)) })
	})
	if err := os.Chmod(target, 0o500); err != nil {
		t.Fatal(err)
	}
	if got := act(t, agentv1.ExecActionCancel); got != agentv1.ExecAckSent {
		t.Fatalf("cancel = %q", got)
	}
	eventually(t, "the program to stop", func() bool { return processStart(child.PID) == "" })
}

func TestCleanupAndSweepKeepALostRunWhoseProgramLives(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a program is only identifiable on Linux")
	}
	home := setHome(t)
	target := makeTarget(t, home, "target-1", time.Now().Add(-time.Hour))
	program := exec.Command("sleep", "30")
	program.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	pid, exited := program.Process.Pid, make(chan struct{})
	go func() { _ = program.Wait(); close(exited) }()
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL); <-exited })
	if err := errors.Join(
		os.WriteFile(filepath.Join(target, fileStarted), []byte(strconv.Itoa(pid)+"\n"), 0o600),
		writeJSON(filepath.Join(target, fileChild), childRecord{PID: pid, Start: processStart(pid), Boot: bootID()}),
	); err != nil {
		t.Fatal(err)
	}
	if got := status(t).State; got != agentv1.ExecStateLost {
		t.Fatalf("state = %s", got)
	}
	if got := act(t, agentv1.ExecActionCleanup); got != agentv1.ExecAckBusy {
		t.Fatalf("cleanup while the program lives = %q", got)
	}
	dir, err := openStateDir("")
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add((agentv1.DefaultExecRetentionDays + 1) * 24 * time.Hour)
	dir.sweep(later)
	if !exists(target) {
		t.Fatal("the sweep removed a target whose program lives")
	}
	if got := act(t, agentv1.ExecActionCancel); got != agentv1.ExecAckSent {
		t.Fatalf("cancel = %q", got)
	}
	<-exited
	dir.sweep(later)
	if exists(target) {
		t.Fatal("the sweep kept a lost target whose program is gone")
	}
}

// A supervisor that shows up after the cancel of a lost target runs nothing.
func TestCancelOfARunThatNeverStarted(t *testing.T) {
	for name, tc := range map[string]struct{ claimed, noMarker bool }{
		"spec not taken":                     {},
		"spec not taken, marker unwritable":  {noMarker: true},
		"spec taken, supervisor not started": {claimed: true},
	} {
		t.Run(name, func(t *testing.T) {
			home := setHome(t)
			target := specTarget(t, home, "target-1", time.Now().Add(-2*startingGrace))
			if tc.claimed {
				if err := os.Rename(filepath.Join(target, fileSpec), filepath.Join(target, fileClaimed)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.noMarker { // a directory in its place cannot be written, also as root
				if err := os.Mkdir(filepath.Join(target, fileCancelled), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if got := act(t, agentv1.ExecActionCancel); got != agentv1.ExecAckDone {
				t.Fatalf("cancel = %q", got)
			}
			if got := status(t); got.State != agentv1.ExecStateLost || !got.Cancelled {
				t.Fatalf("status = %+v", got)
			}
			if exists(filepath.Join(target, fileSpec)) {
				t.Fatal("a late supervisor can still take the spec")
			}
			if !tc.claimed {
				if code := supervise(t, target); code != ExitNoReply {
					t.Fatalf("late supervisor = %d", code)
				}
			}
			if got := readFile(t, filepath.Join(home, "count")); got != "" {
				t.Fatalf("the program ran: %q", got)
			}
		})
	}
}

// A launch that has not written the spec yet cannot be stopped without a
// marker, so the cancel must not claim it was.
func TestCancelDuringALaunchWithoutAMarkerIsRefused(t *testing.T) {
	home := setHome(t)
	target := makeTarget(t, home, "target-1", time.Now())
	if err := os.Mkdir(filepath.Join(target, fileCancelled), 0o700); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "cancel", send(t, seal(t, newRequest(agentv1.ExecActionCancel))), agentv1.RefusalUnavailable)
}
