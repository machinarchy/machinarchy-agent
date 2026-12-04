package ephemeral

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// A detached run owns ROOT/exec/ops/OPERATION/TARGET (mode 0700):
//
//	launch.lock  held by the executor while it launches
//	alive.lock   held by the supervisor while it lives
//	meta.json    format version, supervisor, retention; written before the start
//	spec.json    what to run; the supervisor takes and deletes it
//	started      the supervisor has it
//	child.json   the program's process, to find it if the supervisor dies
//	stdout stderr
//	timedout cancelled   markers
//	exit         exit status, written last and atomically
const (
	fileLaunchLock = "launch.lock"
	fileAliveLock  = "alive.lock"
	fileMeta       = "meta.json"
	fileSpec       = "spec.json"
	fileClaimed    = "spec.claimed"
	fileStarted    = "started"
	fileChild      = "child.json"
	fileStdout     = "stdout"
	fileStderr     = "stderr"
	fileTimedOut   = "timedout"
	fileCancelled  = "cancelled"
	fileExit       = "exit"
)

const targetVersion = 1

const (
	// startingGrace is how long a target whose supervisor has not shown up yet
	// counts as running.
	startingGrace  = time.Minute
	startWait      = 5 * time.Second
	maxSpecBytes   = 1 << 20
	systemdTimeout = 30 * time.Second
)

type targetMeta struct {
	Version       int       `json:"version"`
	Supervisor    string    `json:"supervisor"`
	Unit          string    `json:"unit,omitempty"`
	Task          string    `json:"task"`
	OperationID   string    `json:"operation_id"`
	Started       time.Time `json:"started"`
	RetentionDays int       `json:"retention_days"`
}

// targetSpec hands the run to the supervisor. Bytes, because the session's
// environment need not be UTF-8.
type targetSpec struct {
	Argv            [][]byte `json:"argv"`
	Env             [][]byte `json:"env"`
	Dir             []byte   `json:"dir"`
	TimeoutSeconds  int      `json:"timeout_seconds"`
	MaxFileBytes    int64    `json:"max_file_bytes"`
	KillGraceMillis int64    `json:"kill_grace_ms"`
}

type childRecord struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
	Boot  string `json:"boot"`
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func readSmall(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: validated state paths
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, maxSpecBytes))
}

func readJSON(path string, out any) error {
	data, err := readSmall(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// writeAtomic leaves either the old file or the complete new one.
func writeAtomic(path string, data []byte) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // G304: validated state paths
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func writeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}

func (d *stateDir) target(operationID, targetID string) string {
	return filepath.Join(d.opsDir(), operationID, targetID)
}

// lockTree guards creating, inspecting and removing target directories. It is
// held only for short steps.
func (d *stateDir) lockTree() (*os.File, error) {
	return lockFile(filepath.Join(d.path, "ops.lock"), true)
}

type targetInfo struct {
	state    agentv1.ExecState
	exitCode int
	meta     targetMeta
}

// inspect reads a target's state. Call it with the tree lock held.
func inspect(target string, now time.Time) targetInfo {
	var info targetInfo
	if stat, err := os.Lstat(target); err != nil || !stat.IsDir() {
		info.state = agentv1.ExecStateMissing
		return info
	}
	metaErr := readJSON(filepath.Join(target, fileMeta), &info.meta)
	hasMeta := !errors.Is(metaErr, fs.ErrNotExist)
	if hasMeta && (metaErr != nil || info.meta.Version != targetVersion) {
		info.state = agentv1.ExecStateUnsupported
		return info
	}
	exited := func() bool {
		data, err := readSmall(filepath.Join(target, fileExit))
		if err != nil {
			return false
		}
		code, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || code < 0 || code > 255 {
			return false
		}
		info.state, info.exitCode = agentv1.ExecStateExited, code
		return true
	}
	switch {
	case exited():
	case lockHeld(filepath.Join(target, fileAliveLock)):
		info.state = agentv1.ExecStateRunning
	case exited(): // it finished between the two checks
	case lockHeld(filepath.Join(target, fileLaunchLock)):
		info.state = agentv1.ExecStateRunning // being launched
	case !hasMeta:
		info.state = agentv1.ExecStateMissing // a launch died before the start
	case !exists(filepath.Join(target, fileStarted)) && now.Sub(info.meta.Started) < startingGrace:
		info.state = agentv1.ExecStateRunning // the supervisor is still starting
	default:
		info.state = agentv1.ExecStateLost
	}
	return info
}

// unitName is unique per target and short enough for systemd.
func unitName(operationID, targetID string) string {
	name := "machinarchy-exec-" + operationID + "-" + targetID
	if len(name) <= 200 {
		return name
	}
	sum := sha256.Sum256([]byte(operationID + "/" + targetID))
	return "machinarchy-exec-" + hex.EncodeToString(sum[:16])
}

func toBytes(values []string) [][]byte {
	out := make([][]byte, len(values))
	for i, value := range values {
		out[i] = []byte(value)
	}
	return out
}

// prepare writes the files of a new target. meta comes last, before the
// start: a directory without it never ran anything.
func (e *executor) prepare(target string, request *agentv1.ExecRequest, argv []string, meta targetMeta) error {
	for _, name := range []string{fileStdout, fileStderr} {
		if err := os.WriteFile(filepath.Join(target, name), nil, 0o600); err != nil {
			return err
		}
	}
	maxBytes := request.Launch.MaxOutputFileBytes
	if maxBytes == 0 {
		maxBytes = agentv1.DefaultExecOutputFileBytes
	}
	spec := targetSpec{Argv: toBytes(argv), Env: toBytes(os.Environ()), Dir: []byte(homeDir()),
		TimeoutSeconds: request.Launch.TimeoutSeconds, MaxFileBytes: maxBytes, KillGraceMillis: e.killGrace.Milliseconds()}
	if err := writeJSON(filepath.Join(target, fileSpec), spec); err != nil {
		return err
	}
	return writeJSON(filepath.Join(target, fileMeta), meta)
}

// startSupervisor runs this executable again, detached from the session. When
// systemd-run fails it falls back to setsid; the spec can be taken only once,
// so two supervisors never run one program.
func (e *executor) startSupervisor(target string, meta *targetMeta, timeoutSeconds int) error {
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	arguments := []string{self, "exec", "--supervise", target}
	if meta.Supervisor != agentv1.ExecSupervisorSetsid {
		options := []string{"--unit=" + meta.Unit, "--collect", "--quiet",
			"-p", "RuntimeMaxSec=" + strconv.Itoa(timeoutSeconds+60), "-p", "KillMode=control-group", "--"}
		if meta.Supervisor == agentv1.ExecSupervisorSystemdUser {
			options = append([]string{"--user"}, options...)
		}
		if _, err := runTool("systemd-run", append(options, arguments...)...); err == nil {
			return nil
		}
		meta.Supervisor, meta.Unit = agentv1.ExecSupervisorSetsid, ""
		if err := writeJSON(filepath.Join(target, fileMeta), meta); err != nil {
			return err
		}
	}
	// Stdio is /dev/null, so the SSH session can end.
	cmd := &exec.Cmd{Path: self, Args: arguments, Dir: "/", SysProcAttr: &syscall.SysProcAttr{Setsid: true}}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() //nolint:errcheck // the exit status is read elsewhere or not needed
	return nil
}

// runTool runs one of the systemd tools with fixed arguments and validated
// identifiers.
func runTool(name string, arguments ...string) (string, error) {
	_, path := programEnv(os.Environ())
	resolved, err := lookPath(name, path)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), systemdTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, resolved, arguments...).Output() //nolint:gosec // G204: no request text but validated identifiers
	return strings.TrimSpace(string(output)), err
}

// selectSupervisor follows ADR-0006 §6: the system manager as root, the user
// manager only with lingering (it stops with the last session otherwise, and
// this session ends right after the launch), else setsid.
func selectSupervisor() string {
	if os.Geteuid() == 0 {
		// The exit status is non-zero for "degraded"; the word decides.
		state, _ := runTool("systemctl", "is-system-running") //nolint:errcheck // the output decides, not the error
		if state == "running" || state == "degraded" || state == "starting" {
			return agentv1.ExecSupervisorSystemd
		}
		return agentv1.ExecSupervisorSetsid
	}
	linger, err := runTool("loginctl", "show-user", strconv.Itoa(os.Geteuid()), "-p", "Linger")
	if err != nil || linger != "Linger=yes" {
		return agentv1.ExecSupervisorSetsid
	}
	if _, err := runTool("systemctl", "--user", "show-environment"); err != nil {
		return agentv1.ExecSupervisorSetsid
	}
	return agentv1.ExecSupervisorSystemdUser
}

// claimTarget creates the target directory, or reports that it exists. The
// returned launch lock is held until the supervisor has started.
func (d *stateDir) claimTarget(target string, now time.Time) (launch *os.File, existing *targetInfo, busy bool, err error) {
	tree, err := d.lockTree()
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tree.Close() }()
	if err := privateDir(filepath.Dir(target)); err != nil {
		return nil, nil, false, err
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return nil, nil, false, err
		}
		if err := privateDir(target); err != nil {
			return nil, nil, false, err
		}
		if lockHeld(filepath.Join(target, fileLaunchLock)) {
			return nil, nil, true, nil
		}
		if exists(filepath.Join(target, fileMeta)) {
			info := inspect(target, now)
			return nil, &info, false, nil
		}
		// A launch died before it could start anything.
		if err := errors.Join(os.RemoveAll(target), os.Mkdir(target, 0o700)); err != nil {
			return nil, nil, false, err
		}
	}
	launch, err = lockFile(filepath.Join(target, fileLaunchLock), true)
	return launch, nil, false, err
}

func (e *executor) launchDetached(dir *stateDir, request *agentv1.ExecRequest, argv []string) *agentv1.ExecReply {
	unavailable := func(message string) *agentv1.ExecReply {
		return e.refusal(request.CommandID, agentv1.RefusalUnavailable, message)
	}
	target := dir.target(request.OperationID, request.TargetID)
	launch, existing, busy, err := dir.claimTarget(target, e.now())
	switch {
	case err != nil:
		return unavailable("the target directory is not usable")
	case busy:
		return e.refusal(request.CommandID, agentv1.RefusalBusy, "this target is being launched")
	case existing != nil:
		// Adopted: never started twice.
		reply := e.describe(request.CommandID, target, *existing)
		reply.Existing = true
		return reply
	}
	defer func() { _ = launch.Close() }()
	meta := targetMeta{Version: targetVersion, Supervisor: e.selectSupervisor(), Task: request.Launch.Task,
		OperationID: request.OperationID, Started: e.now().UTC(), RetentionDays: request.Launch.RetentionDays}
	if meta.RetentionDays == 0 {
		meta.RetentionDays = agentv1.DefaultExecRetentionDays
	}
	if meta.Supervisor != agentv1.ExecSupervisorSetsid {
		meta.Unit = unitName(request.OperationID, request.TargetID)
	}
	err = e.prepare(target, request, argv, meta)
	if err == nil {
		err = e.startSupervisor(target, &meta, request.Launch.TimeoutSeconds)
	}
	if err != nil {
		_ = os.RemoveAll(target) // nothing was started
		dir.logTask(e.now(), request.Launch.Task, request.OperationID, outcomeFailed)
		return unavailable("the supervisor could not be started")
	}
	for deadline := time.Now().Add(startWait); !exists(filepath.Join(target, fileStarted)) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	_ = launch.Close()
	reply := e.inspectLocked(dir, request.CommandID, target)
	dir.sweep(e.now())
	return reply
}

// inspectLocked is inspect and describe under the tree lock.
func (e *executor) inspectLocked(dir *stateDir, commandID, target string) *agentv1.ExecReply {
	tree, err := dir.lockTree()
	if err != nil {
		return e.refusal(commandID, agentv1.RefusalUnavailable, "the state directory is not usable")
	}
	defer func() { _ = tree.Close() }()
	return e.describe(commandID, target, inspect(target, e.now()))
}

// describe puts a target's state, without output, in a reply.
func (e *executor) describe(commandID, target string, info targetInfo) *agentv1.ExecReply {
	reply := e.reply(commandID)
	reply.State = info.state
	if info.state == agentv1.ExecStateMissing || info.state == agentv1.ExecStateUnsupported {
		return reply
	}
	reply.Supervisor = info.meta.Supervisor
	if info.state == agentv1.ExecStateExited {
		reply.ExitCode = &info.exitCode
	}
	reply.TimedOut = exists(filepath.Join(target, fileTimedOut))
	reply.Cancelled = exists(filepath.Join(target, fileCancelled))
	return reply
}

// chunk returns up to ExecChunkBytes from an offset. The first ExecHeadBytes
// are always delivered; past them a reader that has fallen behind skips to the
// end.
func chunk(path string, from int64) *agentv1.ExecStream {
	stream := &agentv1.ExecStream{}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: validated state paths
	if err != nil {
		return stream
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return stream
	}
	stream.Size = info.Size()
	from = min(from, stream.Size)
	if from >= agentv1.ExecHeadBytes && stream.Size-from > agentv1.ExecChunkBytes {
		from = stream.Size - agentv1.ExecChunkBytes
	}
	data := make([]byte, min(stream.Size-from, agentv1.ExecChunkBytes))
	n, _ := file.ReadAt(data, from) //nolint:errcheck // a short read returns what is there
	stream.From, stream.Data = from, data[:n]
	return stream
}

func (e *executor) status(dir *stateDir, request *agentv1.ExecRequest) *agentv1.ExecReply {
	target := dir.target(request.OperationID, request.TargetID)
	// The state is read first: after "exited" the output is complete.
	reply := e.inspectLocked(dir, request.CommandID, target)
	switch reply.State {
	case agentv1.ExecStateRunning, agentv1.ExecStateExited, agentv1.ExecStateLost:
		var query agentv1.ExecStatusQuery
		if request.Status != nil {
			query = *request.Status
		}
		reply.Stdout = chunk(filepath.Join(target, fileStdout), query.StdoutFrom)
		reply.Stderr = chunk(filepath.Join(target, fileStderr), query.StderrFrom)
	}
	return reply
}

// orphan returns the process group of a program whose supervisor died, if it
// is verifiably still the same process.
func orphan(target string) (int, bool) {
	var child childRecord
	if readJSON(filepath.Join(target, fileChild), &child) != nil || child.PID <= 1 {
		return 0, false
	}
	return child.PID, child.Start != "" && child.Boot == bootID() && child.Start == processStart(child.PID)
}

// cancel stops the program. A live supervisor is asked through the marker (TERM
// at once, KILL after 10 s), a program that survived its supervisor is
// signalled here, and a supervisor that has not started loses the spec, so it
// can never run the program. When the marker cannot be written (a full disk),
// the program is signalled or the spec removed instead.
func (e *executor) cancel(dir *stateDir, request *agentv1.ExecRequest) *agentv1.ExecReply {
	target := dir.target(request.OperationID, request.TargetID)
	path := func(name string) string { return filepath.Join(target, name) }
	reply := e.reply(request.CommandID)
	reply.Ack = agentv1.ExecAckDone
	// On a read-only file system the lock cannot be opened; the cancel goes on.
	tree, lockErr := dir.lockTree()
	info := inspect(target, e.now())
	group, alive := 0, false
	if info.state == agentv1.ExecStateRunning || info.state == agentv1.ExecStateLost {
		group, alive = orphan(target) // the recorded program, verifiably
	}
	mark := func() error { return os.WriteFile(path(fileCancelled), nil, 0o600) }
	started := exists(path(fileStarted))
	signal := false
	var err error
	switch {
	case info.state == agentv1.ExecStateRunning || alive:
		reply.Ack = agentv1.ExecAckSent
		err = mark()
		switch {
		case alive && (err != nil || info.state == agentv1.ExecStateLost):
			signal, err = true, nil
		case err != nil && !started && os.Remove(path(fileSpec)) == nil:
			reply.Ack, err = agentv1.ExecAckDone, nil
		}
	case info.state == agentv1.ExecStateLost && !started:
		// Marked too: a supervisor may have taken the spec and not yet looked.
		err = mark()
		removeErr := os.Remove(path(fileSpec))
		if removeErr == nil || errors.Is(removeErr, fs.ErrNotExist) && !exists(path(fileClaimed)) {
			err = nil // nothing is left to run
		}
	}
	if lockErr == nil {
		_ = tree.Close()
	}
	if err != nil {
		return e.refusal(request.CommandID, agentv1.RefusalUnavailable, "the cancellation could not be recorded")
	}
	if signal {
		terminate(group, e.killGrace)
	}
	return reply
}

// lostButAlive is a lost target whose program still runs. It is kept, so that
// cancel can find the program.
func lostButAlive(target string, info targetInfo) bool {
	if info.state != agentv1.ExecStateLost {
		return false
	}
	_, alive := orphan(target)
	return alive
}

// remove deletes a target and its operation directory once empty.
func (d *stateDir) remove(target string, info targetInfo, now time.Time) error {
	if info.state == agentv1.ExecStateLost {
		d.logTask(now, info.meta.Task, info.meta.OperationID, outcomeLost)
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(target)) // fails while other targets remain
	return nil
}

func (e *executor) cleanup(dir *stateDir, request *agentv1.ExecRequest) *agentv1.ExecReply {
	target := dir.target(request.OperationID, request.TargetID)
	tree, err := dir.lockTree()
	if err != nil {
		return e.refusal(request.CommandID, agentv1.RefusalUnavailable, "the state directory is not usable")
	}
	defer func() { _ = tree.Close() }()
	info := inspect(target, e.now())
	reply := e.reply(request.CommandID)
	reply.Ack = agentv1.ExecAckDone
	switch {
	case info.state == agentv1.ExecStateRunning, lostButAlive(target, info),
		info.state == agentv1.ExecStateUnsupported &&
			(lockHeld(filepath.Join(target, fileAliveLock)) || lockHeld(filepath.Join(target, fileLaunchLock))):
		reply.Ack = agentv1.ExecAckBusy
	case exists(target):
		if err := dir.remove(target, info, e.now()); err != nil {
			return e.refusal(request.CommandID, agentv1.RefusalUnavailable, "the target could not be removed")
		}
	}
	return reply
}

// lastActivity is the newest change of a target's result files.
func lastActivity(target string) time.Time {
	var newest time.Time
	for _, name := range []string{"", fileMeta, fileStdout, fileStderr, fileExit} {
		if info, err := os.Lstat(filepath.Join(target, name)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

func (d *stateDir) targets() []string {
	var targets []string
	operations, _ := os.ReadDir(d.opsDir()) //nolint:errcheck // an unreadable directory has no targets
	for _, operation := range operations {
		entries, _ := os.ReadDir(filepath.Join(d.opsDir(), operation.Name())) //nolint:errcheck // an unreadable directory has no targets
		for _, entry := range entries {
			targets = append(targets, filepath.Join(d.opsDir(), operation.Name(), entry.Name()))
		}
	}
	return targets
}

// sweep removes finished and lost targets older than their retention, except a
// lost one whose program still runs. A target of a newer format is left for the
// executor that understands it.
func (d *stateDir) sweep(now time.Time) {
	tree, err := d.lockTree()
	if err != nil {
		return
	}
	defer func() { _ = tree.Close() }()
	for _, target := range d.targets() {
		info := inspect(target, now)
		if info.state == agentv1.ExecStateRunning || info.state == agentv1.ExecStateUnsupported || lostButAlive(target, info) {
			continue
		}
		days := info.meta.RetentionDays
		if days < 1 {
			days = agentv1.DefaultExecRetentionDays
		}
		if now.Sub(lastActivity(target)) > time.Duration(days)*24*time.Hour {
			_ = d.remove(target, info, now) //nolint:errcheck // retried by the next launch
		}
	}
}
