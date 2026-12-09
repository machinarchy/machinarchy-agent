// Package providers runs configuration items on this host (ADR-0008): one
// provider per item type, behind the same checks. Only the root executor
// service uses it. Nothing here runs a shell, and only package, service, user
// and group items run another program (ADR-0011, ADR-0012, ADR-0013).
package providers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// Resource is one validated item.
type Resource interface {
	// Key identifies what the item manages, as configv1.TargetKey does.
	Key() string
	// Observe reads the managed properties and changes nothing.
	Observe(ctx context.Context) (Observation, error)
	// Diff compares an observation with the item, without I/O.
	Diff(Observation) []configv1.Change
	// Apply changes the target only. changed reports that something may have
	// been written, also together with an error.
	Apply(ctx context.Context, observed Observation) (changed bool, err error)
}

// secretUser is a Resource whose spec refers to a secret. UseSecret is called
// with the value before Observe.
type secretUser interface {
	SecretRef() (configv1.SecretRef, bool)
	UseSecret(value []byte)
}

// Observation holds the current managed properties. It stays on the host.
type Observation interface {
	// Properties is the value the fingerprint covers.
	Properties() any
}

// Type validates a spec. It reads and changes nothing. Its error is a *Failure.
type Type func(spec json.RawMessage) (Resource, error)

// Types are the item types of this build, by name.
type Types map[string]Type

// NewTypes returns the types as they work on a real host.
func NewTypes() Types {
	return Types{
		configv1.TypeFile:      FileType(FileOptions{}),
		configv1.TypeDirectory: DirectoryType(FileOptions{}),
		configv1.TypePackage:   PackageType(PackageOptions{}),
		configv1.TypeService:   ServiceType(ServiceOptions{}),
		configv1.TypeUser:      UserType(AccountOptions{}),
		configv1.TypeGroup:     GroupType(AccountOptions{}),
	}
}

// Failure is a classed item error. Message must never hold content or secrets.
type Failure struct {
	Class   configv1.ErrorClass
	Message string
}

func (f *Failure) Error() string { return string(f.Class) + ": " + f.Message }

func failure(class configv1.ErrorClass, message string) *Failure {
	return &Failure{Class: class, Message: message}
}

// Request is one configuration task.
type Request struct {
	Apply bool
	Input configv1.TaskInput
	// Allowed is the host scope: whether this task may act on the target.
	Allowed func(itemType, key string) bool
	// Grantable is whether the host allows a user item to give or take a
	// group (ADR-0013 D8). Nil allows none.
	Grantable func(group string) bool
	// Secrets are the values that matched the task (configv1.MatchSecrets).
	Secrets map[configv1.SecretRef][]byte
	// Unpinned applies items without comparing the observed state to a planned
	// fingerprint. Only a catalog run sets it: a catalog is an approved desired
	// state, not a plan of one observed difference (ADR-0015 D9).
	Unpinned bool
}

// Run handles the items one at a time, in the order of their requires, and in
// document order where none applies (machinarchy ADR-084). A failed item does
// not stop the others; in an apply, only the items that require it, directly
// or not, are skipped. Every item has exactly one result, in input order.
func Run(ctx context.Context, types Types, request Request) configv1.TaskOutput {
	items := request.Input.Items
	output := configv1.TaskOutput{Items: make([]configv1.ItemResult, len(items))}
	ids, requires := make([]string, len(items)), make([][]string, len(items))
	for i, item := range items {
		ids[i], requires[i] = item.ID, item.Requires
	}
	order, cycle := configv1.Order(ids, requires)
	if len(cycle) > 0 {
		// DecodeTaskInput refuses a cycle; this keeps one result per item.
		for i, item := range items {
			output.Items[i] = configv1.ItemResult{ID: item.ID, Type: item.Type, Status: configv1.StatusFailed,
				Error: describe(failure(configv1.ClassInvalidSpec, "the items require each other in a cycle"))}
		}
		return output
	}
	index := map[string]int{}
	for i, id := range ids {
		index[id] = i
	}
	for _, i := range order {
		if request.Apply && ctx.Err() == nil {
			if blocked := blockedBy(items[i], index, output.Items); len(blocked) > 0 {
				output.Items[i] = configv1.ItemResult{ID: items[i].ID, Type: items[i].Type, Status: configv1.StatusSkipped,
					BlockedBy: blocked, Error: &configv1.ItemError{Class: configv1.ClassDependencyFailed, Message: "a required item did not complete"}}
				continue
			}
		}
		output.Items[i] = runItem(ctx, types, request, items[i])
	}
	output.Bound()
	return output
}

// blockedBy returns the direct dependencies of item that stopped it: those that
// ended failed, unknown, not_run or skipped. A task that leaves a dependency
// out is refused when decoded, so every one has a result.
func blockedBy(item configv1.TaskItem, index map[string]int, results []configv1.ItemResult) []string {
	var blocked []string
	for _, id := range item.Requires {
		switch results[index[id]].Status {
		case configv1.StatusFailed, configv1.StatusUnknown, configv1.StatusNotRun, configv1.StatusSkipped:
			blocked = append(blocked, id)
		}
	}
	return blocked
}

func runItem(ctx context.Context, types Types, request Request, item configv1.TaskItem) (result configv1.ItemResult) {
	result = configv1.ItemResult{ID: item.ID, Type: item.Type}
	if err := ctx.Err(); err != nil {
		result.Status, result.Error = configv1.StatusNotRun, describe(err)
		return result
	}
	writing := false
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("item provider panicked", "item", item.ID, "type", item.Type)
			result.Status = configv1.StatusFailed
			if writing {
				result.Status, result.HostMayHaveChanged = configv1.StatusUnknown, true
			}
			result.Error = &configv1.ItemError{Class: configv1.ClassInternal, Message: "the provider failed unexpectedly"}
		}
	}()
	fail := func(err error) configv1.ItemResult {
		result.Status, result.Error = configv1.StatusFailed, describe(err)
		return result
	}
	build, known := types[item.Type]
	if !known {
		return fail(failure(configv1.ClassUnsupportedItem, "this executor does not know the item type"))
	}
	resource, err := build(item.Spec)
	if err != nil {
		return fail(err)
	}
	if request.Allowed == nil || !request.Allowed(item.Type, resource.Key()) {
		return fail(failure(configv1.ClassNotAllowed, "the target is outside what this host allows"))
	}
	if member, ok := resource.(membershipUser); ok {
		member.useGrants(request.Grantable)
	}
	if user, ok := resource.(secretUser); ok {
		if ref, needed := user.SecretRef(); needed {
			// There is no cached or default value (machinarchy ADR-079 §3).
			value, given := request.Secrets[ref]
			if !given {
				return fail(failure(configv1.ClassSecretUnavailable, "the value of the referenced secret was not delivered"))
			}
			user.UseSecret(value)
		}
	}
	observed, err := resource.Observe(ctx)
	if err != nil {
		return fail(err)
	}
	changes := resource.Diff(observed)
	result.Changes = changes
	if result.Fingerprint, err = fingerprint(request.Input.FingerprintKey, item.Type, resource.Key(), observed); err != nil {
		return fail(err)
	}
	if !request.Apply {
		result.Status = configv1.StatusCompliant
		if len(changes) > 0 {
			result.Status = configv1.StatusDrifted
		}
		return result
	}
	// Nothing to write, also when the same plan is applied again.
	if len(changes) == 0 {
		result.Status = configv1.StatusUnchanged
		return result
	}
	if !request.Unpinned && !hmac.Equal([]byte(result.Fingerprint), []byte(item.Fingerprint)) {
		return fail(failure(configv1.ClassStalePlan, "the target changed since the plan"))
	}
	writing = true
	changed, err := resource.Apply(ctx, observed)
	result.HostMayHaveChanged = changed
	if err != nil {
		return fail(err)
	}
	// What was written is checked even when the task is being stopped.
	after, err := resource.Observe(context.WithoutCancel(ctx))
	if err != nil {
		result.Status, result.Error = configv1.StatusUnknown, describe(err)
		return result
	}
	if len(resource.Diff(after)) > 0 {
		return fail(failure(configv1.ClassVerificationFailed, "a difference remains after the change"))
	}
	result.Status = configv1.StatusChanged
	return result
}

func fingerprint(key []byte, itemType, target string, observed Observation) (string, error) {
	encoded, err := json.Marshal([]any{itemType, target, observed.Properties()})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(encoded)
	return "sha256:" + hex.EncodeToString(mac.Sum(nil)), nil
}

// describe classes an error. Only a Failure's own words reach the result.
func describe(err error) *configv1.ItemError {
	var known *Failure
	class, message := configv1.ClassIOError, "a read or write failed"
	switch {
	case errors.As(err, &known):
		class, message = known.Class, known.Message
	case errors.Is(err, context.DeadlineExceeded):
		class, message = configv1.ClassTimedOut, "the deadline passed"
	case errors.Is(err, context.Canceled):
		class, message = configv1.ClassCancelled, "the task was cancelled"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		class, message = configv1.ClassPermissionDenied, "the operating system refused"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT), errors.Is(err, syscall.EMFILE),
		errors.Is(err, syscall.ENFILE), errors.Is(err, syscall.ENOMEM):
		class, message = configv1.ClassInsufficientResources, "no space, memory or file handles"
	default:
		// Only the system's error number: the error's text may hold a path,
		// which is part of the task.
		var errno syscall.Errno
		_ = errors.As(err, &errno)
		slog.Error("item failed", "errno", int(errno), "reason", errno.Error())
	}
	return &configv1.ItemError{Class: class, Message: message}
}
