package agentv1

import (
	"errors"
	"strings"
	"time"
)

// Capability names supported by this protocol version.
const (
	CapabilityRuntimeInfo    = "runtime.info"
	CapabilitySystemFacts    = "system.facts"
	CapabilityServiceStatus  = "service.status"
	CapabilityServiceControl = "service.control"
	CapabilitySystemPackages = "system.packages"
)

// ValidCapabilityName reports whether name is syntactically valid
// (dot-separated identifiers).
func ValidCapabilityName(name string) bool {
	if name == "" || len(name) > MaxIdentifierLength {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if !ValidIdentifier(part) {
			return false
		}
	}
	return true
}

// RuntimeInfo is the output of runtime.info (input: {}).
type RuntimeInfo struct {
	AgentVersion string   `json:"agent_version"`
	GoVersion    string   `json:"go_version"`
	OS           string   `json:"os"`
	Architecture string   `json:"architecture"`
	CPUCount     int      `json:"cpu_count"`
	Capabilities []string `json:"capabilities"`
}

// SystemFacts is the output of system.facts (input: {}). Optional fields are
// omitted when the platform cannot report them.
type SystemFacts struct {
	CollectedAt   time.Time        `json:"collected_at"`
	Hostname      string           `json:"hostname"`
	OS            OperatingSystem  `json:"os"`
	Architecture  string           `json:"architecture"`
	LogicalCPUs   int              `json:"logical_cpus"`
	Memory        *CapacityFacts   `json:"memory,omitempty"`
	RootFS        *CapacityFacts   `json:"root_fs,omitempty"`
	UptimeSeconds *uint64          `json:"uptime_seconds,omitempty"`
	Agent         AgentRuntimeInfo `json:"agent"`
	// Disks are the mounted local filesystems, one per device, at most
	// MaxFactDisks.
	Disks []DiskFacts `json:"disks,omitempty"`
	// Interfaces are the network interfaces without loopback and container or
	// bridge plumbing, at most MaxFactInterfaces.
	Interfaces []InterfaceFacts `json:"interfaces,omitempty"`
	// Custom are the operator's static facts, at most MaxCustomFacts. A key is
	// at most MaxCustomFactKey bytes of [a-z0-9_.-] and starts and ends with a
	// letter or digit; a value is 1 to MaxCustomFactValue bytes of UTF-8
	// without control characters.
	Custom map[string]string `json:"custom,omitempty"`
	// CustomTruncated reports that some custom input was left out.
	CustomTruncated bool `json:"custom_truncated,omitempty"`
}

// Bounds of the SystemFacts lists. An agent may report fewer entries to keep
// the whole output small.
const (
	MaxFactDisks      = 16
	MaxFactInterfaces = 16
	MaxFactAddresses  = 8 // per interface
	MaxCustomFacts    = 32
)

// Byte bounds of one custom fact.
const (
	MaxCustomFactKey   = 50
	MaxCustomFactValue = 128
)

// SystemPackages is the output of system.packages (input: {}). It lists the
// installed packages, sorted by name, version and architecture; one name may
// appear more than once.
type SystemPackages struct {
	CollectedAt time.Time `json:"collected_at"`
	// Manager is PackageManagerDpkg or PackageManagerRPM.
	Manager  string    `json:"manager"`
	Packages []Package `json:"packages"`
	// Truncated reports that at least one installed package was left out.
	Truncated bool `json:"truncated"`
}

// Package is one installed package.
type Package struct {
	Name string `json:"name"`
	// Version is the manager's version string, "epoch:version-release" when an
	// rpm package has an epoch.
	Version      string `json:"version"`
	Architecture string `json:"architecture,omitempty"`
}

// Package managers.
const (
	PackageManagerDpkg = "dpkg"
	PackageManagerRPM  = "rpm"
)

// Bounds of SystemPackages. MaxPackagesOutput bounds the encoded output; an
// agent with a lower output limit reports fewer packages.
const (
	MaxPackages            = 5000
	MaxPackagesOutput      = 200 << 10
	MaxPackageName         = 128
	MaxPackageVersion      = 128
	MaxPackageArchitecture = 32
)

// DiskFacts describes one mounted filesystem.
type DiskFacts struct {
	Mount          string `json:"mount"`
	Device         string `json:"device"`
	Filesystem     string `json:"filesystem"`
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// InterfaceFacts describes one network interface.
type InterfaceFacts struct {
	Name string `json:"name"`
	MAC  string `json:"mac,omitempty"`
	Up   bool   `json:"up"`
	// Addresses are in CIDR form, without link-local addresses.
	Addresses []string `json:"addresses,omitempty"`
}

// OperatingSystem identifies the host OS.
type OperatingSystem struct {
	Platform string `json:"platform"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Kernel   string `json:"kernel,omitempty"`
}

// CapacityFacts reports total and available bytes.
type CapacityFacts struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// AgentRuntimeInfo identifies the reporting agent build.
type AgentRuntimeInfo struct {
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
}

// ServiceStatusRequest is the input of service.status.
type ServiceStatusRequest struct {
	Service string `json:"service"`
}

// ServiceStatus is the output of service.status.
type ServiceStatus struct {
	Service       string `json:"service"`
	LoadState     string `json:"load_state"`
	ActiveState   string `json:"active_state"`
	SubState      string `json:"sub_state"`
	UnitFileState string `json:"unit_file_state,omitempty"`
	Description   string `json:"description,omitempty"`
}

// ServiceControlRequest is the input of service.control.
type ServiceControlRequest struct {
	Service string `json:"service"`
	Action  string `json:"action"`
}

// ServiceControlResponse is the output of service.control.
type ServiceControlResponse struct {
	Service string `json:"service"`
	Action  string `json:"action"`
	Result  string `json:"result"`
}

// Service actions accepted by service.control. Anything else is rejected
// before reaching systemctl.
const (
	ServiceActionStart   = "start"
	ServiceActionStop    = "stop"
	ServiceActionRestart = "restart"
)

// ValidateServiceAction accepts only the fixed lifecycle verbs.
func ValidateServiceAction(action string) error {
	switch action {
	case ServiceActionStart, ServiceActionStop, ServiceActionRestart:
		return nil
	}
	return errors.New("service action must be start, stop, or restart")
}

// ValidateServiceName accepts exact systemd service unit names such as
// "nginx.service" or "getty@tty1.service".
func ValidateServiceName(name string) error {
	if len(name) <= len(".service") || len(name) > 255 || !strings.HasSuffix(name, ".service") ||
		strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return errors.New("service must be an exact .service unit name")
	}
	for _, r := range name {
		if !isIdentifierRune(r) && r != '.' && r != '@' {
			return errors.New("service unit name contains an invalid character")
		}
	}
	return nil
}
