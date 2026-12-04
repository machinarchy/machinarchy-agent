package capabilities

import (
	"log/slog"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// NewEphemeral builds the registry of ephemeral mode (ADR-0006 §2):
// system.facts and nothing else. exec.run is not a capability; only package
// ephemeral can run it, and no option adds anything here.
func NewEphemeral(agentVersion string, logger *slog.Logger) *Registry {
	return &Registry{capabilities: map[string]Capability{
		agentv1.CapabilitySystemFacts: systemFacts(agentVersion, logger),
	}}
}
