package providers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// fakeResource differs from its item until applied. The spec says how it ends:
// {"fail":true} fails the write, {"unknown":true} fails the check after it.
type fakeResource struct {
	spec struct {
		ID                       string
		Fail, Unknown, Compliant bool
	}
	applied bool
	calls   *[]string
}

type fakeObservation struct{}

func (fakeObservation) Properties() any { return nil }

func (r *fakeResource) Key() string { return r.spec.ID }
func (r *fakeResource) Observe(context.Context) (Observation, error) {
	if r.applied && r.spec.Unknown {
		return nil, errors.New("read failed")
	}
	return fakeObservation{}, nil
}

func (r *fakeResource) Diff(Observation) []configv1.Change {
	if r.applied || r.spec.Compliant {
		return nil
	}
	return []configv1.Change{{Property: "state"}}
}

func (r *fakeResource) Apply(context.Context, Observation) (bool, error) {
	*r.calls = append(*r.calls, r.spec.ID)
	if r.spec.Fail {
		return false, failure(configv1.ClassIOError, "no")
	}
	r.applied = true
	return true, nil
}

func runFake(t *testing.T, apply bool, items ...configv1.TaskItem) (configv1.TaskOutput, []string) {
	ctx := context.Background()
	t.Helper()
	var calls []string
	wrapped := Types{"fake": func(spec json.RawMessage) (Resource, error) {
		r := &fakeResource{calls: &calls}
		if err := json.Unmarshal(spec, &r.spec); err != nil {
			return nil, err
		}
		return r, nil
	}}
	for i := range items {
		items[i].Type = "fake"
		if items[i].Fingerprint == "" && apply {
			items[i].Fingerprint = "sha256:x"
		}
	}
	// Every item's fingerprint is compared with the real one, so take it from
	// an observation first.
	if apply {
		observed := Run(ctx, wrapped, Request{Input: configv1.TaskInput{FingerprintKey: make([]byte, 32), Items: items},
			Allowed: func(string, string) bool { return true }})
		for i := range items {
			items[i].Fingerprint = observed.Items[i].Fingerprint
		}
	}
	calls = nil
	output := Run(ctx, wrapped, Request{Apply: apply, Input: configv1.TaskInput{FingerprintKey: make([]byte, 32), Items: items},
		Allowed: func(string, string) bool { return true }})
	return output, calls
}

func item(id string, flags string, requires ...string) configv1.TaskItem {
	spec := `{"id":"` + id + `"` + strings.TrimSuffix(strings.TrimPrefix(flags, "{"), "}")
	if flags != "{}" {
		spec = `{"id":"` + id + `",` + strings.TrimSuffix(strings.TrimPrefix(flags, "{"), "}")
	}
	return configv1.TaskItem{ID: id, Spec: json.RawMessage(spec + "}"), Requires: requires}
}

func statuses(output configv1.TaskOutput) []configv1.Status {
	found := make([]configv1.Status, len(output.Items))
	for i, result := range output.Items {
		found[i] = result.Status
	}
	return found
}

func TestApplyRunsInDependencyOrderAndReportsInInputOrder(t *testing.T) {
	output, calls := runFake(t, true,
		item("service", `{}`, "package"), item("other", `{}`), item("package", `{}`))
	// "other" is ready first among the free items, but "package" must precede
	// "service"; ready items go in document order.
	if want := []string{"other", "package", "service"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("run order = %v, want %v", calls, want)
	}
	var ids []string
	for _, result := range output.Items {
		ids = append(ids, result.ID)
	}
	if !reflect.DeepEqual(ids, []string{"service", "other", "package"}) {
		t.Fatalf("result order = %v", ids)
	}
	for _, status := range statuses(output) {
		if status != configv1.StatusChanged {
			t.Fatalf("statuses = %v", statuses(output))
		}
	}
}

func TestFailedDependencySkipsDependentsOnly(t *testing.T) {
	output, calls := runFake(t, true,
		item("package", `{"fail":true}`),
		item("service", `{}`, "package"),
		item("unit-file", `{}`, "service", "free"),
		item("free", `{}`),
		item("ok-dependent", `{}`, "free"))
	want := []configv1.Status{configv1.StatusFailed, configv1.StatusSkipped, configv1.StatusSkipped, configv1.StatusChanged, configv1.StatusChanged}
	if got := statuses(output); !reflect.DeepEqual(got, want) {
		t.Fatalf("statuses = %v, want %v", got, want)
	}
	if len(calls) != 3 {
		t.Errorf("a skipped item was started: %v", calls)
	}
	service, unit := output.Items[1], output.Items[2]
	if service.Error == nil || service.Error.Class != configv1.ClassDependencyFailed || !reflect.DeepEqual(service.BlockedBy, []string{"package"}) || service.HostMayHaveChanged {
		t.Errorf("service = %+v", service)
	}
	// Only the direct dependency that stopped the item is named.
	if !reflect.DeepEqual(unit.BlockedBy, []string{"service"}) {
		t.Errorf("unit-file blockedBy = %v", unit.BlockedBy)
	}
}

func TestUnknownDependencySkipsDependents(t *testing.T) {
	output, _ := runFake(t, true,
		item("package", `{"unknown":true}`), item("service", `{}`, "package"))
	if got := statuses(output); !reflect.DeepEqual(got, []configv1.Status{configv1.StatusUnknown, configv1.StatusSkipped}) {
		t.Fatalf("statuses = %v", got)
	}
}

func TestUnchangedDependencyAllowsDependents(t *testing.T) {
	output, _ := runFake(t, true,
		item("package", `{"compliant":true}`), item("service", `{}`, "package"))
	if got := statuses(output); !reflect.DeepEqual(got, []configv1.Status{configv1.StatusUnchanged, configv1.StatusChanged}) {
		t.Fatalf("statuses = %v", got)
	}
}

func TestObserveNeverSkips(t *testing.T) {
	output, _ := runFake(t, false,
		item("package", `{"fail":true}`), item("service", `{}`, "package"))
	for _, result := range output.Items {
		if result.Status != configv1.StatusDrifted || result.BlockedBy != nil {
			t.Fatalf("result = %+v", result)
		}
	}
}

func TestCancelledTaskLeavesUnstartedItemsNotRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	output := Run(ctx, Types{}, Request{Apply: true, Input: configv1.TaskInput{Items: []configv1.TaskItem{
		item("package", `{}`), item("service", `{}`, "package")}}})
	for _, result := range output.Items {
		if result.Status != configv1.StatusNotRun || result.Error.Class != configv1.ClassCancelled || result.BlockedBy != nil {
			t.Fatalf("result = %+v", result)
		}
	}
}
