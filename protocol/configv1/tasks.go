package configv1

import (
	"encoding/json"
	"regexp"
	"unicode/utf8"
)

// Inputs and results of the configuration tasks config.observe and
// config.apply (item provider contract §3–§7).

// FingerprintKeyBytes is the length of the random key the controller makes for
// one plan.
const FingerprintKeyBytes = 32

// Bounds of a task result.
const (
	// MaxMessageBytes and MaxChangesBytes bound one item's message and its
	// encoded changes.
	MaxMessageBytes = 256
	MaxChangesBytes = 1 << 10
	// MaxResultBytes bounds the encoded TaskOutput.
	MaxResultBytes = 64 << 10
)

var fingerprintPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// TaskInput is the input of config.observe and config.apply. Items run in
// order.
type TaskInput struct {
	FingerprintKey []byte     `json:"fingerprintKey"`
	Items          []TaskItem `json:"items"`
	// Secrets binds the value of each secret reference the items hold. It is
	// omitted when they hold none.
	Secrets []SecretBinding `json:"secrets,omitempty"`
}

// TaskItem is one item of a task. Fingerprint is the planned one and is set for
// config.apply only.
type TaskItem struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Spec        json.RawMessage `json:"spec"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	// Requires lists the ids of items of this task that run before this one.
	// It holds no id of an item the task leaves out (ADR-084 §6).
	Requires []string `json:"requires,omitempty"`
}

// DecodeTaskInput reads the input of config.apply (apply true) or
// config.observe. It refuses the task as a whole for a bad shape: unknown or
// duplicate fields, a wrong key length, no items or too many, a bad or repeated
// id, a type that is not a name, a spec that is not an object, and a missing,
// malformed or unexpected fingerprint. Whether a type is known and its spec
// valid is decided per item by the executor. The error is an Errors.
func DecodeTaskInput(data []byte, apply bool) (TaskInput, error) {
	return decodeTaskInput(data, apply)
}

// DecodeCatalogInput reads the input of a catalog (agentv1.Catalog): the shape
// of a config.apply input whose items carry no fingerprint, which is refused.
// A catalog states what the host should be, not the state a plan observed, so
// the executor does not pin a run to an observed state (ADR-0015 D9).
func DecodeCatalogInput(data []byte) (TaskInput, error) {
	return decodeTaskInput(data, false)
}

// decodeTaskInput decodes the input; apply says whether each item must carry
// the planned fingerprint (true) or must not (false).
func decodeTaskInput(data []byte, apply bool) (TaskInput, error) {
	var errs Errors
	var input TaskInput
	if code := check(data, MaxDepth); code != "" {
		errs.add("", "", code)
		return TaskInput{}, errs
	}
	fields, ok := object(data)
	if !ok {
		errs.add("", "", CodeInvalidType)
		return TaskInput{}, errs
	}
	unknown(fields, &errs, "", "", "fingerprintKey", "items", "secrets")
	if raw, given := fields["secrets"]; given {
		input.Secrets = decodeSecretBindings(raw, &errs)
	}
	if _, isText := text(fields["fingerprintKey"]); !isText ||
		json.Unmarshal(fields["fingerprintKey"], &input.FingerprintKey) != nil || len(input.FingerprintKey) != FingerprintKeyBytes {
		errs.add("", "/fingerprintKey", CodeInvalidValue)
	}
	items, isArray := array(fields["items"])
	switch {
	case !isArray || len(items) == 0:
		errs.add("", "/items", CodeRequired)
	case len(items) > MaxItems:
		errs.add("", "/items", CodeTooManyItems)
	default:
		seen := map[string]bool{}
		for i, raw := range items {
			input.Items = append(input.Items, decodeTaskItem(raw, apply, seen, &errs, itemPointer(i)))
		}
		ids, requires := make([]string, len(input.Items)), make([][]string, len(input.Items))
		for i, item := range input.Items {
			ids[i], requires[i] = item.ID, item.Requires
		}
		checkRequires(ids, requires, &errs)
	}
	if len(errs) > 0 {
		return TaskInput{}, errs
	}
	return input, nil
}

func decodeTaskItem(raw json.RawMessage, apply bool, seen map[string]bool, errs *Errors, pointer string) TaskItem {
	fields, ok := object(raw)
	if !ok {
		errs.add("", pointer, CodeInvalidType)
		return TaskItem{}
	}
	item := TaskItem{Spec: fields["spec"]}
	item.ID, _ = text(fields["id"])
	id := shownID(item.ID)
	switch {
	case id == "":
		errs.add("", pointer+"/id", CodeInvalidValue)
	case seen[id]:
		errs.add(id, pointer+"/id", CodeDuplicateID)
	}
	seen[id] = true
	if item.Type, _ = text(fields["type"]); !validItemID(item.Type) {
		errs.add(id, pointer+"/type", CodeInvalidValue)
	}
	if _, isObject := object(item.Spec); !isObject {
		errs.add(id, pointer+"/spec", CodeInvalidType)
	}
	known := []string{"id", "type", "spec", "requires"}
	if raw, present := fields["requires"]; present {
		item.Requires = decodeRequires(raw, errs, id, pointer+"/requires")
	}
	if apply {
		known = append(known, "fingerprint")
		if item.Fingerprint, _ = text(fields["fingerprint"]); !fingerprintPattern.MatchString(item.Fingerprint) {
			errs.add(id, pointer+"/fingerprint", CodeInvalidValue)
		}
	}
	unknown(fields, errs, id, pointer, known...)
	return item
}

// Status is the end of one item.
type Status string

// Item statuses. Compliant and drifted come from config.observe, unchanged,
// changed, unknown and skipped from config.apply.
const (
	StatusCompliant Status = "compliant"
	StatusDrifted   Status = "drifted"
	StatusUnchanged Status = "unchanged"
	StatusChanged   Status = "changed"
	StatusFailed    Status = "failed"
	StatusNotRun    Status = "not_run"
	StatusUnknown   Status = "unknown"
	// StatusSkipped is an apply item that was not started because a required
	// item did not end unchanged or changed (ADR-084 §5).
	StatusSkipped Status = "skipped"
)

// ErrorClass says why an item failed. The set is closed: adding one is a
// protocol change, and a reader shows an unknown class as internal.
type ErrorClass string

// Error classes.
const (
	ClassInvalidSpec           ErrorClass = "invalid_spec"
	ClassUnsupportedItem       ErrorClass = "unsupported_item"
	ClassUnsupportedPlatform   ErrorClass = "unsupported_platform"
	ClassNotAllowed            ErrorClass = "not_allowed"
	ClassPermissionDenied      ErrorClass = "permission_denied"
	ClassPreconditionFailed    ErrorClass = "precondition_failed"
	ClassConflict              ErrorClass = "conflict"
	ClassStalePlan             ErrorClass = "stale_plan"
	ClassSecretUnavailable     ErrorClass = "secret_unavailable"
	ClassInsufficientResources ErrorClass = "insufficient_resources"
	ClassIOError               ErrorClass = "io_error"
	ClassVerificationFailed    ErrorClass = "verification_failed"
	ClassTimedOut              ErrorClass = "timed_out"
	ClassCancelled             ErrorClass = "cancelled"
	ClassInternal              ErrorClass = "internal"
	// ClassDependencyFailed is the class of a skipped item.
	ClassDependencyFailed ErrorClass = "dependency_failed"
)

// Change is one differing property. From and To are set for metadata only:
// never for content, its size or a digest.
type Change struct {
	Property string `json:"property"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
}

// ItemError describes a failed or not-run item. Message never holds content or
// secret values.
type ItemError struct {
	Class   ErrorClass `json:"class"`
	Message string     `json:"message,omitempty"`
}

// ItemResult is the result of one item.
type ItemResult struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"`
	Status      Status     `json:"status"`
	Changes     []Change   `json:"changes,omitempty"`
	Fingerprint string     `json:"fingerprint,omitempty"`
	Error       *ItemError `json:"error,omitempty"`
	// BlockedBy lists the direct dependencies that stopped a skipped item, at
	// most MaxBlockedBy.
	BlockedBy []string `json:"blockedBy,omitempty"`
	// HostMayHaveChanged: something may have been written.
	HostMayHaveChanged bool `json:"hostMayHaveChanged"`
	// Truncated: changes or the message were cut or dropped.
	Truncated bool `json:"truncated,omitempty"`
}

// TaskOutput has exactly one result per input item, in the same order.
type TaskOutput struct {
	Items []ItemResult `json:"items"`
}

// Bound cuts messages and changes to their limits and then, if the encoded
// output still exceeds MaxResultBytes, drops changes and after them messages.
// No item, status or error class is ever dropped.
func (o *TaskOutput) Bound() {
	for i := range o.Items {
		item := &o.Items[i]
		if item.Error != nil && len(item.Error.Message) > MaxMessageBytes {
			cut := MaxMessageBytes
			for cut > 0 && !utf8.RuneStart(item.Error.Message[cut]) {
				cut--
			}
			item.Error.Message, item.Truncated = item.Error.Message[:cut], true
		}
		for len(item.Changes) > 0 && encodedSize(item.Changes) > MaxChangesBytes {
			item.Changes, item.Truncated = item.Changes[:len(item.Changes)-1], true
		}
	}
	for i := len(o.Items) - 1; i >= 0 && encodedSize(o) > MaxResultBytes; i-- {
		if len(o.Items[i].Changes) > 0 {
			o.Items[i].Changes, o.Items[i].Truncated = nil, true
		}
	}
	for i := len(o.Items) - 1; i >= 0 && encodedSize(o) > MaxResultBytes; i-- {
		if e := o.Items[i].Error; e != nil && e.Message != "" {
			e.Message, o.Items[i].Truncated = "", true
		}
	}
}

func encodedSize(value any) int {
	encoded, err := json.Marshal(value)
	if err != nil {
		return 0 // these types always encode
	}
	return len(encoded)
}
