package ephemeral

import (
	"errors"
	"io"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// This file is what the root executor service (ADR-0007) shares with ephemeral
// mode: the replay ledger, the task log and the attached run.

// ErrLedgerFull: the ledger holds its maximum of unexpired commands.
var ErrLedgerFull = errLedgerFull

// Ledger is the replay ledger and task log under one state root.
type Ledger struct{ dir *stateDir }

// OpenLedger opens, creating it if needed, the state under an absolute root
// that belongs to this user.
func OpenLedger(root string) (*Ledger, error) {
	if root == "" {
		return nil, errors.New("a state root is required")
	}
	dir, err := openStateDir(root)
	if err != nil {
		return nil, err
	}
	return &Ledger{dir: dir}, nil
}

// Record adds a command ID before its task starts. It returns fs.ErrExist for
// a replay and ErrLedgerFull when full.
func (l *Ledger) Record(commandID string, expires, now time.Time) error {
	return l.dir.recordCommand(commandID, expires, now)
}

// LogTask appends one owner-only line: never argv or output.
func (l *Ledger) LogTask(at time.Time, task, operationID string, exitCode int, timedOut, cancelled bool) {
	l.dir.logTask(at, task, operationID, outcome(exitCode, timedOut, cancelled))
}

// Attached is one program run for a caller that stays connected.
type Attached struct {
	Argv []string
	Env  []string
	Dir  string
	// Timeout stops the program; so do Stop and a failed write to Session,
	// which gets an empty line every KeepAlive.
	Timeout   time.Duration
	KillGrace time.Duration
	KeepAlive time.Duration
	Stop      <-chan struct{}
	Session   io.Writer
}

// RunAttached runs the program as ephemeral mode does and puts its end in
// reply. Zero KillGrace and KeepAlive take the ephemeral defaults.
func RunAttached(run Attached, reply *agentv1.ExecReply) {
	if run.KillGrace <= 0 {
		run.KillGrace = killGrace
	}
	if run.KeepAlive <= 0 {
		run.KeepAlive = keepAliveStep
	}
	e := &executor{Options: Options{Stdout: run.Session, Stop: run.Stop}, killGrace: run.KillGrace, keepAlive: run.KeepAlive}
	e.attached(reply, program{argv: run.Argv, env: run.Env, dir: run.Dir, timeout: run.Timeout})
}
