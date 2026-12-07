package agentv1

import (
	"encoding/hex"
	"errors"
	"strings"
)

// Privileged tasks (ADR-0007). A request marked privileged is a signed command
// or exec.request envelope that the agent, or ephemeral mode, forwards
// unchanged to the host's root executor service. The service answers with one
// framed ExecReply.

// Tasks of the root executor service only. It also offers CapabilitySystemFacts
// and, for exec.request envelopes, TaskExecRun.
const (
	// TaskExecutorProbe (input {}, output ExecutorProbe) writes the command ID
	// to a root-owned file.
	TaskExecutorProbe = "executor.probe"
	// TaskExecutorUpgrade (input ExecutorUpgradeInput, output ExecutorUpgrade)
	// replaces the root executor with the build sent after the envelope.
	TaskExecutorUpgrade = "executor.upgrade"
)

// Configuration tasks (ADR-0008), also of the root executor service only. Input
// is configv1.TaskInput and output configv1.TaskOutput. A task that ran
// succeeds whatever its items report.
const (
	TaskConfigObserve = "config.observe"
	TaskConfigApply   = "config.apply"
)

// MaxExecutorBytes bounds the build of an executor.upgrade.
const MaxExecutorBytes = 64 << 20

// ExecutorProbe is the output of executor.probe.
type ExecutorProbe struct {
	ExecutorVersion string `json:"executor_version"`
}

// ExecutorUpgradeInput names the new build. The process that forwards the
// request sends its own executable, which must be that build.
type ExecutorUpgradeInput struct {
	SHA256 string `json:"sha256"` // lower-case hex
	Size   int64  `json:"size"`
}

// Validate checks the checksum form and the size bound.
func (i *ExecutorUpgradeInput) Validate() error {
	if len(i.SHA256) != 64 || i.SHA256 != strings.ToLower(i.SHA256) {
		return errors.New("sha256 must be 64 lower-case hex digits")
	}
	if _, err := hex.DecodeString(i.SHA256); err != nil {
		return errors.New("sha256 must be 64 lower-case hex digits")
	}
	if i.Size < 1 || i.Size > MaxExecutorBytes {
		return errors.New("size is out of range")
	}
	return nil
}

// ExecutorUpgrade is the output of executor.upgrade.
type ExecutorUpgrade struct {
	SHA256 string `json:"sha256"`
	// Unchanged: the build was already installed.
	Unchanged bool `json:"unchanged,omitempty"`
}

// Codes of privileged requests, used both as Result.Code (status rejected, or
// unknown for CodePrivilegedReplyLost) and as ExecRefusal.Code.
const (
	// CodePrivilegedExecutorMissing: the host has no root executor service.
	CodePrivilegedExecutorMissing = "privileged_executor_missing"
	// CodePrivilegedExecutorDenied: the service is there but the caller is not
	// allowed to use it.
	CodePrivilegedExecutorDenied = "privileged_executor_denied"
	// CodeTaskNotAllowed: the host's allow list does not name the task.
	CodeTaskNotAllowed = "task_not_allowed_on_host"
	// CodePrivilegedReplyLost: the request was sent and no reply came back.
	// The outcome is unknown.
	CodePrivilegedReplyLost = "privileged_reply_lost"
)
