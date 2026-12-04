package capabilities

import (
	"os"
	"slices"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func TestEphemeralRegistryHasOnlySystemFacts(t *testing.T) {
	if got := NewEphemeral("v", nil).Names(); !slices.Equal(got, []string{agentv1.CapabilitySystemFacts}) {
		t.Fatalf("Names() = %v", got)
	}
}

// exec.run must never be a resident capability, however the agent is set up.
func TestResidentRegistryNeverHasExecRun(t *testing.T) {
	executable, err := os.Executable() // stands in for systemctl
	if err != nil {
		t.Fatal(err)
	}
	for name, options := range map[string]Options{
		"defaults": {},
		"services": {ServiceEnabled: true, Services: ServiceOptions{SystemctlPath: executable, Allowed: []string{"a.service"}, ControlEnabled: true}},
	} {
		options.container = func() bool { return false }
		registry, err := New(options)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := registry.Lookup(agentv1.TaskExecRun); ok {
			t.Errorf("%s: the resident registry has exec.run", name)
		}
	}
}
