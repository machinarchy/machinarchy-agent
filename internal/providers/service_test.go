package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// fakeSystemd answers as systemctl on a host with one unit.
type fakeSystemd struct {
	unit map[string]string
	// others are the ActiveState of related units.
	others   map[string]string
	failing  string // the verb that fails
	onChange func(ctx context.Context)
	changes  []string
}

func newSystemd() *fakeSystemd {
	return &fakeSystemd{others: map[string]string{}, unit: map[string]string{
		"Id": "web.service", "LoadState": "loaded", "ActiveState": "inactive",
		"UnitFileState": "disabled", "NeedDaemonReload": "no",
	}}
}

func (f *fakeSystemd) run(ctx context.Context, path string, args ...string) (programResult, error) {
	separator := slices.Index(args, "--")
	if path != systemctl || args[0] != "--no-ask-password" || separator < 0 {
		return programResult{code: 1}, nil
	}
	units := args[separator+1:]
	if args[1] == "show" {
		var blocks []string
		for _, unit := range units {
			if len(units) == 1 && unit == "web.service" && strings.Contains(args[2], "LoadState") {
				var lines []string
				for key, value := range f.unit {
					lines = append(lines, key+"="+value)
				}
				blocks = append(blocks, strings.Join(lines, "\n"))
				continue
			}
			state := f.others[unit]
			if state == "" {
				state = "inactive"
			}
			blocks = append(blocks, "Id="+unit+"\nActiveState="+state)
		}
		return programResult{output: strings.Join(blocks, "\n\n") + "\n"}, nil
	}
	f.changes = append(f.changes, strings.Join(args[1:separator], " "))
	if f.onChange != nil {
		f.onChange(ctx)
	}
	verb := args[separator-1]
	if verb == f.failing {
		return programResult{code: 1}, nil
	}
	switch verb {
	case "start":
		f.unit["ActiveState"] = "active"
	case "stop":
		f.unit["ActiveState"] = "inactive"
	case "enable":
		f.unit["UnitFileState"] = "enabled"
	case "disable":
		f.unit["UnitFileState"] = "disabled"
	}
	return programResult{}, nil
}

func runService(ctx context.Context, f *fakeSystemd, apply bool, spec, fingerprint string) configv1.ItemResult {
	types := Types{configv1.TypeService: ServiceType(ServiceOptions{Run: f.run, Booted: func() bool { return true }})}
	return Run(ctx, types, Request{
		Apply: apply, Allowed: func(string, string) bool { return true },
		Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
			{ID: "a", Type: configv1.TypeService, Spec: json.RawMessage(spec), Fingerprint: fingerprint},
		}},
	}).Items[0]
}

func applyService(f *fakeSystemd, spec string) configv1.ItemResult {
	plan := runService(context.Background(), f, false, spec, "")
	return runService(context.Background(), f, true, spec, plan.Fingerprint)
}

func TestServiceChangesInOrder(t *testing.T) {
	f := newSystemd()
	up := `{"name":"web.service","state":"running","enabled":true}`
	plan := runService(context.Background(), f, false, up, "")
	if plan.Status != configv1.StatusDrifted || len(plan.Changes) != 2 || len(f.changes) != 0 {
		t.Fatalf("plan = %+v, changes run %v", plan, f.changes)
	}
	if got := applyService(f, up); got.Status != configv1.StatusChanged || !got.HostMayHaveChanged {
		t.Fatalf("apply = %+v %+v", got, got.Error)
	}
	if got := applyService(f, up); got.Status != configv1.StatusUnchanged {
		t.Fatalf("again = %+v", got)
	}
	if got := applyService(f, `{"name":"web.service","state":"stopped","enabled":false}`); got.Status != configv1.StatusChanged {
		t.Fatalf("down = %+v %+v", got, got.Error)
	}
	want := []string{"enable", "start", "stop", "disable"}
	if !slices.Equal(f.changes, want) {
		t.Fatalf("changes = %q, want %q", f.changes, want)
	}
}

func TestServiceManagesOnlyWhatIsGiven(t *testing.T) {
	f := newSystemd()
	// A static unit can be started when enabled is not managed.
	f.unit["UnitFileState"] = "static"
	if got := applyService(f, `{"name":"web.service","state":"running"}`); got.Status != configv1.StatusChanged || !slices.Equal(f.changes, []string{"start"}) {
		t.Fatalf("static = %+v %v", got, f.changes)
	}
	f = newSystemd()
	if got := applyService(f, `{"name":"web.service","enabled":true}`); got.Status != configv1.StatusChanged || !slices.Equal(f.changes, []string{"enable"}) {
		t.Fatalf("enable only = %+v %v", got, f.changes)
	}
	f = newSystemd()
	f.unit["ActiveState"] = "failed"
	if got := runService(context.Background(), f, false, `{"name":"web.service","state":"stopped"}`, ""); got.Status != configv1.StatusCompliant {
		t.Fatalf("failed counts as stopped: %+v", got)
	}
}

func TestServiceRefusals(t *testing.T) {
	up := `{"name":"web.service","state":"running","enabled":true}`
	down := `{"name":"web.service","state":"stopped"}`
	for name, c := range map[string]struct {
		spec  string
		set   map[string]string
		other string
		class configv1.ErrorClass
	}{
		"missing":             {spec: up, set: map[string]string{"LoadState": "not-found"}},
		"masked":              {spec: up, set: map[string]string{"LoadState": "masked"}},
		"broken":              {spec: up, set: map[string]string{"LoadState": "bad-setting"}},
		"alias":               {spec: up, set: map[string]string{"Id": "ssh.service"}},
		"needs reload":        {spec: up, set: map[string]string{"NeedDaemonReload": "yes"}},
		"static":              {spec: up, set: map[string]string{"UnitFileState": "static"}},
		"until reboot":        {spec: up, set: map[string]string{"UnitFileState": "enabled-runtime"}},
		"conflict":            {spec: up, set: map[string]string{"Conflicts": "shutdown.target rival.service"}, other: "rival.service"},
		"conflicted by":       {spec: up, set: map[string]string{"ConflictedBy": "rival.service"}, other: "rival.service"},
		"required by":         {spec: down, set: map[string]string{"ActiveState": "active", "RequiredBy": "app.service"}, other: "app.service"},
		"requisite of":        {spec: down, set: map[string]string{"ActiveState": "active", "RequisiteOf": "app.service"}, other: "app.service"},
		"bound by":            {spec: down, set: map[string]string{"ActiveState": "active", "BoundBy": "app.service"}, other: "app.service"},
		"part of":             {spec: down, set: map[string]string{"ActiveState": "active", "ConsistsOf": "app.service"}, other: "app.service"},
		"propagates":          {spec: down, set: map[string]string{"ActiveState": "active", "PropagatesStopTo": "app.service"}, other: "app.service"},
		"protected stop":      {spec: `{"name":"sshd.service","state":"stopped"}`, class: configv1.ClassNotAllowed},
		"protected disable":   {spec: `{"name":"systemd-journald.service","enabled":false}`, class: configv1.ClassNotAllowed},
		"agent":               {spec: `{"name":"machinarchy-agent.service","state":"stopped"}`, class: configv1.ClassNotAllowed},
		"invalid":             {spec: `{"name":"web.service"}`, class: configv1.ClassInvalidSpec},
		"unreadable activity": {spec: up, set: map[string]string{"ActiveState": ""}, class: configv1.ClassIOError},
	} {
		f := newSystemd()
		for key, value := range c.set {
			f.unit[key] = value
		}
		if c.other != "" {
			f.others[c.other] = "active"
		}
		class := c.class
		if class == "" {
			class = configv1.ClassPreconditionFailed
		}
		got := runService(context.Background(), f, false, c.spec, "")
		if got.Status != configv1.StatusFailed || got.Error == nil || got.Error.Class != class || len(f.changes) != 0 {
			t.Errorf("%s: %+v %+v, changes %v", name, got, got.Error, f.changes)
		}
	}
}

// Another unit may become active between the plan and the change.
func TestServiceChecksAgainBeforeStopping(t *testing.T) {
	f := newSystemd()
	f.unit["ActiveState"], f.unit["RequiredBy"] = "active", "app.service"
	down := `{"name":"web.service","state":"stopped"}`
	item, err := ServiceType(ServiceOptions{Run: f.run, Booted: func() bool { return true }})(json.RawMessage(down))
	if err != nil {
		t.Fatal(err)
	}
	observed, err := item.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.others["app.service"] = "active"
	if changed, err := item.Apply(context.Background(), observed); changed || err == nil || len(f.changes) != 0 {
		t.Fatalf("changed %v, err %v, ran %v", changed, err, f.changes)
	}
}

func TestServiceFailureAndCancellation(t *testing.T) {
	up := `{"name":"web.service","state":"running","enabled":true}`
	f := newSystemd()
	f.failing = "start"
	got := applyService(f, up)
	if got.Status != configv1.StatusFailed || got.Error.Class != configv1.ClassPreconditionFailed || !got.HostMayHaveChanged {
		t.Fatalf("failed start = %+v %+v", got, got.Error)
	}

	// Stopped before the first change: nothing runs.
	f = newSystemd()
	plan := runService(context.Background(), f, false, up, "")
	item, err := ServiceType(ServiceOptions{Run: f.run, Booted: func() bool { return true }})(json.RawMessage(up))
	if err != nil {
		t.Fatal(err)
	}
	observed, err := item.Observe(context.Background())
	if err != nil || plan.Status != configv1.StatusDrifted {
		t.Fatal(err, plan)
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if changed, err := item.Apply(ended, observed); changed || err == nil || len(f.changes) != 0 {
		t.Fatalf("cancelled: changed %v, err %v, ran %v", changed, err, f.changes)
	}

	// Once started, every change is made and none is signalled (ADR-0012 D8).
	f = newSystemd()
	ctx, stop := context.WithCancel(context.Background())
	f.onChange = func(running context.Context) {
		stop()
		if running.Err() != nil {
			t.Error("a started change was signalled")
		}
	}
	fingerprint := runService(context.Background(), f, false, up, "").Fingerprint
	if got := runService(ctx, f, true, up, fingerprint); got.Status != configv1.StatusChanged || len(f.changes) != 2 {
		t.Fatalf("cancel after start = %+v %+v %v", got, got.Error, f.changes)
	}
}

func TestServiceNeedsSystemd(t *testing.T) {
	item, err := ServiceType(ServiceOptions{Booted: func() bool { return false }})(json.RawMessage(`{"name":"web.service","state":"running"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := item.Observe(context.Background()); err == nil {
		t.Fatal("observed without systemd")
	}
}
