package providers

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// A service item (ADR-0012) runs systemctl by fixed path and argv, without a
// shell. Its output decides what happens and never leaves the host.

const (
	systemctl = "/usr/bin/systemctl"
	// systemdRunning exists only on a host booted with systemd.
	systemdRunning = "/run/systemd/system"
	// maxRelatedUnits bounds the units asked about in one check.
	maxRelatedUnits = 256
)

// systemctlEnv is the whole environment of systemctl.
var systemctlEnv = []string{
	"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
	"LC_ALL=C",
	"SYSTEMD_PAGER=",
	"SYSTEMD_COLORS=0",
}

// ServiceOptions replaces how a service item reaches the host, for tests. The
// zero value is the real host.
type ServiceOptions struct {
	// Run runs a program. With ctx ending, the program is killed; a change is
	// given a context that never ends (ADR-0012 D8).
	Run func(ctx context.Context, path string, args ...string) (programResult, error)
	// Booted reports that the host was booted with systemd.
	Booted func() bool
}

// neverStopped are never stopped or disabled, whatever the host allows
// (ADR-0012 D5): the way back to the host, and what runs it.
var neverStopped = []string{
	"ssh.service", "sshd.service", "dbus.service", "dbus-broker.service", "NetworkManager.service",
}

var neverStoppedPrefixes = []string{"systemd-", "machinarchy-"}

func protectedService(name string) bool {
	return slices.Contains(neverStopped, name) ||
		slices.ContainsFunc(neverStoppedPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

// ServiceType is the provider of service items (ADR-0012).
func ServiceType(options ServiceOptions) Type {
	if options.Run == nil {
		options.Run = func(ctx context.Context, path string, args ...string) (programResult, error) {
			return runProgramEnv(ctx, systemctlEnv, path, args...)
		}
	}
	if options.Booted == nil {
		options.Booted = func() bool {
			info, err := os.Stat(systemdRunning)
			return err == nil && info.IsDir()
		}
	}
	return func(raw json.RawMessage) (Resource, error) {
		spec, err := configv1.ParseServiceSpec(raw)
		if err != nil {
			return nil, specFailure(err)
		}
		stops := spec.State != nil && *spec.State == configv1.StateStopped
		disables := spec.Enabled != nil && !*spec.Enabled
		if (stops || disables) && protectedService(spec.Name) {
			return nil, failure(configv1.ClassNotAllowed, "no item may stop or disable this unit")
		}
		return &serviceItem{options: options, name: spec.Name, state: spec.State, enabled: spec.Enabled}, nil
	}
}

type serviceItem struct {
	options ServiceOptions
	name    string
	state   *string // nil: not managed
	enabled *bool   // nil: not managed
}

type serviceObservation struct {
	// state is "running", "stopped" or systemd's word for a state between.
	state   string
	enabled bool
	// managed says which of the two the item covers.
	hasState, hasEnabled bool
	// stoppedBy and startedBy are the units a stop or a start would stop.
	stoppedBy, startedBy []string
}

// Properties covers the managed properties only.
func (o serviceObservation) Properties() any {
	properties := map[string]string{}
	if o.hasState {
		properties["state"] = o.state
	}
	if o.hasEnabled {
		properties["enabled"] = strconv.FormatBool(o.enabled)
	}
	return properties
}

func (s *serviceItem) Key() string { return s.name }

// The unit properties read, and nothing else (ADR-0012 D7). Starting a unit
// stops what it conflicts with; stopping it stops what depends on it (D4).
var (
	startStops = []string{"Conflicts", "ConflictedBy"}
	stopStops  = []string{"RequiredBy", "RequisiteOf", "BoundBy", "ConsistsOf", "PropagatesStopTo"}
	unitFields = append(append([]string{"Id", "LoadState", "ActiveState", "UnitFileState", "NeedDaemonReload"}, startStops...), stopStops...)
)

// Observe also checks that a needed change is one the item may make, so that a
// plan reports what an apply would refuse.
func (s *serviceItem) Observe(ctx context.Context) (Observation, error) {
	if !s.options.Booted() {
		return nil, failure(configv1.ClassPreconditionFailed, "this host is not booted with systemd")
	}
	blocks, err := s.show(ctx, unitFields, s.name)
	if err != nil {
		return nil, err
	}
	unit := blocks[0]
	switch {
	case unit["LoadState"] == "not-found":
		return nil, failure(configv1.ClassPreconditionFailed, "the unit does not exist")
	case unit["LoadState"] == "masked":
		return nil, failure(configv1.ClassPreconditionFailed, "the unit is masked")
	case unit["Id"] != s.name:
		return nil, failure(configv1.ClassPreconditionFailed, "the name is an alias of another unit")
	case unit["LoadState"] != "loaded":
		return nil, failure(configv1.ClassPreconditionFailed, "systemd cannot load the unit")
	case unit["NeedDaemonReload"] != "no":
		return nil, failure(configv1.ClassPreconditionFailed, "the unit changed on disk; systemd needs a daemon-reload")
	}
	observed := serviceObservation{hasState: s.state != nil, hasEnabled: s.enabled != nil}
	switch active := unit["ActiveState"]; active {
	case "active":
		observed.state = configv1.StateRunning
	case "inactive", "failed":
		observed.state = configv1.StateStopped
	case "activating", "deactivating", "reloading", "refreshing", "maintenance":
		observed.state = active
	default:
		return nil, failure(configv1.ClassIOError, "the unit's state could not be read")
	}
	if s.enabled != nil {
		switch unit["UnitFileState"] {
		case "enabled":
			observed.enabled = true
		case "disabled":
		default:
			return nil, failure(configv1.ClassPreconditionFailed, "the unit cannot be enabled or disabled")
		}
	}
	for _, property := range startStops {
		observed.startedBy = append(observed.startedBy, strings.Fields(unit[property])...)
	}
	for _, property := range stopStops {
		observed.stoppedBy = append(observed.stoppedBy, strings.Fields(unit[property])...)
	}
	if err := s.check(ctx, observed); err != nil {
		return nil, err
	}
	return observed, nil
}

// check refuses a state change that would stop another unit.
func (s *serviceItem) check(ctx context.Context, observed serviceObservation) error {
	if s.state == nil || observed.state == *s.state {
		return nil
	}
	related := observed.stoppedBy
	if *s.state == configv1.StateRunning {
		related = observed.startedBy
	}
	slices.Sort(related)
	related = slices.Compact(related)
	if len(related) == 0 {
		return nil
	}
	if len(related) > maxRelatedUnits {
		return failure(configv1.ClassPreconditionFailed, "too many units depend on this one to check")
	}
	blocks, err := s.show(ctx, []string{"Id", "ActiveState"}, related...)
	if err != nil {
		return err
	}
	for _, block := range blocks {
		if block["ActiveState"] != "inactive" && block["ActiveState"] != "failed" {
			return failure(configv1.ClassPreconditionFailed, "the change would stop another active unit")
		}
	}
	return nil
}

// show reads the properties of the units: one block each, in order.
func (s *serviceItem) show(ctx context.Context, properties []string, units ...string) ([]map[string]string, error) {
	args := append([]string{"--no-ask-password", "show", "--property=" + strings.Join(properties, ","), "--"}, units...)
	result, err := s.options.Run(ctx, systemctl, args...)
	if stopped := ctx.Err(); stopped != nil {
		return nil, stopped
	}
	unreadable := failure(configv1.ClassIOError, "systemd could not be asked about the unit")
	if err != nil || result.code != 0 || result.cut {
		return nil, unreadable
	}
	var blocks []map[string]string
	for text := range strings.SplitSeq(strings.TrimRight(result.output, "\n"), "\n\n") {
		block := map[string]string{}
		for line := range strings.SplitSeq(text, "\n") {
			if key, value, found := strings.Cut(line, "="); found {
				block[key] = value
			}
		}
		// Anything incomplete would read as "nothing depends on it".
		if _, found := block["ActiveState"]; !found {
			return nil, unreadable
		}
		blocks = append(blocks, block)
	}
	if len(blocks) != len(units) {
		return nil, unreadable
	}
	return blocks, nil
}

func (s *serviceItem) Diff(observed Observation) []configv1.Change {
	o, ok := observed.(serviceObservation)
	if !ok {
		return nil
	}
	var changes []configv1.Change
	if s.state != nil && o.state != *s.state {
		changes = append(changes, configv1.Change{Property: "state", From: o.state, To: *s.state})
	}
	if s.enabled != nil && o.enabled != *s.enabled {
		changes = append(changes, configv1.Change{Property: "enabled", From: strconv.FormatBool(o.enabled), To: strconv.FormatBool(*s.enabled)})
	}
	return changes
}

// verbs are the changes in order: enable before start, stop before disable.
func (s *serviceItem) verbs(o serviceObservation) []string {
	var enable, disable, start, stop []string
	if s.enabled != nil && o.enabled != *s.enabled {
		if *s.enabled {
			enable = []string{"enable"}
		} else {
			disable = []string{"disable"}
		}
	}
	if s.state != nil && o.state != *s.state {
		if *s.state == configv1.StateRunning {
			start = []string{"start"}
		} else {
			stop = []string{"stop"}
		}
	}
	return slices.Concat(enable, start, stop, disable)
}

// Apply checks the other units once more, right before the change.
func (s *serviceItem) Apply(ctx context.Context, observed Observation) (bool, error) {
	o, ok := observed.(serviceObservation)
	if !ok {
		return false, failure(configv1.ClassInternal, "no observation")
	}
	if err := s.check(ctx, o); err != nil {
		return false, err
	}
	// The last moment at which the item may still be stopped.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	changed := false
	for _, verb := range s.verbs(o) {
		// enable and disable keep systemctl's own reload: without it systemd
		// reports the unit as changed on disk (ADR-0012, implementation notes).
		result, err := s.options.Run(context.WithoutCancel(ctx), systemctl, "--no-ask-password", verb, "--", s.name)
		changed = true
		if err != nil {
			return changed, failure(configv1.ClassIOError, "systemctl could not be run to its end")
		}
		if result.code != 0 {
			return changed, failure(configv1.ClassPreconditionFailed, "systemd reported a failure; see the journal on the host")
		}
	}
	return changed, nil
}
