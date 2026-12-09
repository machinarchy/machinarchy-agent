// Package config loads and validates the agent's process configuration from
// environment variables. It never logs or returns secret values in errors.
package config

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/metrics"
	"github.com/machinarchy/machinarchy-agent/internal/transport"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// Environment variable names.
const (
	EnvEnvironment             = "MACHINARCHY_ENVIRONMENT"
	EnvLogLevel                = "MACHINARCHY_LOG_LEVEL"
	EnvServerURL               = "MACHINARCHY_AGENT_SERVER_URL"
	EnvServerCAFile            = "MACHINARCHY_AGENT_SERVER_CA_FILE"
	EnvRequestTimeout          = "MACHINARCHY_AGENT_REQUEST_TIMEOUT"
	EnvShutdownTimeout         = "MACHINARCHY_AGENT_SHUTDOWN_TIMEOUT"
	EnvStateFile               = "MACHINARCHY_AGENT_STATE_FILE"
	EnvControllerPublicKey     = "MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY"
	EnvControllerPublicKeyFile = "MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY_FILE"
	EnvEnrollmentToken         = "MACHINARCHY_AGENT_ENROLLMENT_TOKEN"      // #nosec G101 -- environment variable name, not a credential
	EnvEnrollmentTokenFile     = "MACHINARCHY_AGENT_ENROLLMENT_TOKEN_FILE" // #nosec G101 -- environment variable name, not a credential
	EnvOperationWorkers        = "MACHINARCHY_AGENT_OPERATION_WORKERS"
	EnvOperationQueueSize      = "MACHINARCHY_AGENT_OPERATION_QUEUE_SIZE"
	EnvOperationTimeout        = "MACHINARCHY_AGENT_OPERATION_TIMEOUT"
	EnvOperationMaxOutput      = "MACHINARCHY_AGENT_OPERATION_MAX_OUTPUT_BYTES"
	EnvServiceManagement       = "MACHINARCHY_AGENT_SERVICE_MANAGEMENT_ENABLED"
	EnvServiceControl          = "MACHINARCHY_AGENT_SERVICE_CONTROL_ENABLED"
	EnvServiceAllowlist        = "MACHINARCHY_AGENT_SERVICE_ALLOWLIST"
	EnvLocalConvergence        = "MACHINARCHY_AGENT_LOCAL_CONVERGENCE_ENABLED"
	EnvSystemctlPath           = "MACHINARCHY_AGENT_SYSTEMCTL_PATH"
	EnvMetricsFile             = "MACHINARCHY_AGENT_METRICS_FILE"
	EnvMetricsInterval         = "MACHINARCHY_AGENT_METRICS_INTERVAL"
)

// removedSettings were accepted by earlier, non-functional builds. Failing on
// them is safer than silently ignoring an operator's intent.
var removedSettings = []string{
	"MACHINARCHY_EVENT_BROKER_URL", "MACHINARCHY_NATS_URL", "MACHINARCHY_AGENT_VERSION",
	"MACHINARCHY_AGENT_STARTUP_TIMEOUT", "MACHINARCHY_AGENT_RECONNECT_JITTER",
	"MACHINARCHY_AGENT_REGISTER_SUBJECT", "MACHINARCHY_AGENT_LEASE_RENEW_SUBJECT",
	"MACHINARCHY_AGENT_EVENT_BUFFER_SIZE", "MACHINARCHY_AGENT_JETSTREAM_STREAM",
	"MACHINARCHY_AGENT_EVENT_NAK_DELAY", "MACHINARCHY_AGENT_OPERATION_MAX_INPUT_BYTES",
	"MACHINARCHY_AGENT_RESULT_PUBLISH_TIMEOUT", "MACHINARCHY_AGENT_OPERATION_STORE_FILE",
	"MACHINARCHY_AGENT_EXECUTION_ENABLED",
	// ADR-059: agents reach the controller only through its gateway. The broker
	// address and credentials are gone; there is no compatibility path.
	"MACHINARCHY_AGENT_NATS_URL", "MACHINARCHY_AGENT_NATS_CREDENTIALS_FILE", "MACHINARCHY_AGENT_NATS_TOKEN",
	"MACHINARCHY_AGENT_NATS_USERNAME", "MACHINARCHY_AGENT_NATS_PASSWORD", "MACHINARCHY_AGENT_NATS_CA_FILE",
	"MACHINARCHY_AGENT_NATS_CERT_FILE", "MACHINARCHY_AGENT_NATS_KEY_FILE", "MACHINARCHY_AGENT_NAME",
	"MACHINARCHY_AGENT_CONNECT_TIMEOUT", "MACHINARCHY_AGENT_RECONNECT_WAIT", "MACHINARCHY_AGENT_DRAIN_TIMEOUT",
}

// Limits for operator-tunable values.
const (
	MaxWorkers        = 64
	MaxQueueSize      = 256
	DefaultOutputSize = 64 << 10
)

// Environments.
const (
	Production  = "production"
	Development = "development"
)

// Server is how the agent reaches the controller's agent gateway.
type Server struct {
	// URL is https://host[:port] (http:// only in development).
	URL string
	// CAFile adds trusted roots for the controller's certificate.
	CAFile string
}

// Config is the validated agent configuration.
type Config struct {
	Environment string
	LogLevel    slog.Level
	Server      Server
	StateFile   string
	// ControllerPublicKeys are the pinned controller keys: one normally, two
	// (current and next) during a signing-key rotation.
	ControllerPublicKeys []ed25519.PublicKey
	// LocalConvergence lets the agent keep controller-signed catalogs and
	// re-apply them on a schedule (ADR-0015). Off by default.
	LocalConvergence    bool
	EnrollmentToken     string
	RequestTimeout      time.Duration
	ShutdownTimeout     time.Duration
	Workers             int
	QueueSize           int
	MaxOperationTimeout time.Duration
	MaxOutputBytes      int
	ServiceEnabled      bool
	Services            capabilities.ServiceOptions
	// MetricsFile is the Prometheus textfile to rewrite (ADR-0004); "" turns
	// metrics off.
	MetricsFile     string
	MetricsInterval time.Duration
}

// Load reads configuration through getenv (os.Getenv in production).
func Load(getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if value := strings.TrimSpace(getenv(key)); value != "" {
			return value
		}
		return fallback
	}
	var removed []string
	for _, key := range removedSettings {
		if getenv(key) != "" {
			removed = append(removed, key)
		}
	}
	if len(removed) > 0 {
		return Config{}, fmt.Errorf("unsupported settings are set (remove them): %s", strings.Join(removed, ", "))
	}

	cfg := Config{
		Environment: strings.ToLower(get(EnvEnvironment, Production)),
		Server: Server{
			URL:    strings.TrimRight(get(EnvServerURL, ""), "/"),
			CAFile: get(EnvServerCAFile, ""),
		},
		Services: capabilities.ServiceOptions{SystemctlPath: get(EnvSystemctlPath, "/usr/bin/systemctl")},
	}
	if cfg.Environment != Production && cfg.Environment != Development {
		return Config{}, fmt.Errorf("%s must be %q or %q", EnvEnvironment, Production, Development)
	}
	var err error
	if cfg.LogLevel, err = parseLevel(get(EnvLogLevel, "info")); err != nil {
		return Config{}, err
	}
	if cfg.StateFile, err = StateFilePath(getenv); err != nil {
		return Config{}, err
	}

	durations := []struct {
		key      string
		target   *time.Duration
		fallback time.Duration
		max      time.Duration
	}{
		{EnvRequestTimeout, &cfg.RequestTimeout, 5 * time.Second, time.Minute},
		{EnvShutdownTimeout, &cfg.ShutdownTimeout, 20 * time.Second, 5 * time.Minute},
		{EnvOperationTimeout, &cfg.MaxOperationTimeout, 5 * time.Minute, agentv1.MaxOperationTimeout},
		{EnvMetricsInterval, &cfg.MetricsInterval, 15 * time.Second, 10 * time.Minute},
	}
	for _, d := range durations {
		if *d.target, err = parseDuration(d.key, get(d.key, ""), d.fallback, d.max); err != nil {
			return Config{}, err
		}
	}
	ints := []struct {
		key           string
		target        *int
		fallback, max int
	}{
		{EnvOperationWorkers, &cfg.Workers, 4, MaxWorkers},
		{EnvOperationQueueSize, &cfg.QueueSize, 32, MaxQueueSize},
		{EnvOperationMaxOutput, &cfg.MaxOutputBytes, DefaultOutputSize, agentv1.MaxOperationOutput},
	}
	for _, i := range ints {
		if *i.target, err = parseInt(i.key, get(i.key, ""), i.fallback, i.max); err != nil {
			return Config{}, err
		}
	}
	if cfg.ServiceEnabled, err = parseBool(EnvServiceManagement, get(EnvServiceManagement, "false")); err != nil {
		return Config{}, err
	}
	if cfg.LocalConvergence, err = parseBool(EnvLocalConvergence, get(EnvLocalConvergence, "false")); err != nil {
		return Config{}, err
	}
	if cfg.Services.ControlEnabled, err = parseBool(EnvServiceControl, get(EnvServiceControl, "false")); err != nil {
		return Config{}, err
	}
	for _, unit := range strings.Split(getenv(EnvServiceAllowlist), ",") {
		if unit = strings.TrimSpace(unit); unit != "" {
			cfg.Services.Allowed = append(cfg.Services.Allowed, unit)
		}
	}

	if cfg.MetricsFile = get(EnvMetricsFile, ""); cfg.MetricsFile != "" {
		if err := metrics.ValidPath(cfg.MetricsFile); err != nil {
			return Config{}, fmt.Errorf("%s: %w", EnvMetricsFile, err)
		}
	}
	if cfg.MetricsInterval < time.Second {
		return Config{}, fmt.Errorf("%s must be at least 1s", EnvMetricsInterval)
	}

	if cfg.ControllerPublicKeys, err = loadControllerKeys(getenv); err != nil {
		return Config{}, err
	}
	if cfg.EnrollmentToken, err = enrollmentToken(getenv); err != nil {
		return Config{}, err
	}
	return cfg, cfg.Validate()
}

// StateFilePath resolves the state file from MACHINARCHY_AGENT_STATE_FILE,
// or the environment's default. It needs nothing else, so the health check
// works without the agent's full configuration.
func StateFilePath(getenv func(string) string) (string, error) {
	path := strings.TrimSpace(getenv(EnvStateFile))
	if path == "" {
		path = "/var/lib/machinarchy-agent/state.json"
		if strings.EqualFold(strings.TrimSpace(getenv(EnvEnvironment)), Development) {
			path = filepath.Join("data", "agent", "state.json")
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", EnvStateFile, err)
	}
	return abs, nil
}

// Validate checks cross-field rules.
func (c Config) Validate() error {
	if c.Server.URL == "" {
		return fmt.Errorf("%s is required", EnvServerURL)
	}
	if _, _, err := transport.ParseServerURL(c.Server.URL, c.Environment == Development); err != nil {
		return fmt.Errorf("%s: %w", EnvServerURL, err)
	}
	if c.Server.CAFile != "" {
		if info, err := os.Stat(c.Server.CAFile); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%s must reference a readable regular file", EnvServerCAFile)
		}
	}
	if len(c.ControllerPublicKeys) == 0 || len(c.ControllerPublicKeys) > MaxControllerKeys {
		return fmt.Errorf("%s or %s is required: one key, or two during a rotation", EnvControllerPublicKey, EnvControllerPublicKeyFile)
	}
	for _, key := range c.ControllerPublicKeys {
		if len(key) != ed25519.PublicKeySize {
			return errors.New("controller public keys must be Ed25519 keys")
		}
	}
	if c.EnrollmentToken != "" && (len(c.EnrollmentToken) < agentv1.MinEnrollmentToken || len(c.EnrollmentToken) > agentv1.MaxEnrollmentToken || !validLine(c.EnrollmentToken, agentv1.MaxEnrollmentToken)) {
		return fmt.Errorf("enrollment token must be %d-%d characters on one line", agentv1.MinEnrollmentToken, agentv1.MaxEnrollmentToken)
	}
	if c.Workers > c.QueueSize {
		return fmt.Errorf("%s must not exceed %s", EnvOperationWorkers, EnvOperationQueueSize)
	}
	if c.Services.ControlEnabled && !c.ServiceEnabled {
		return fmt.Errorf("%s requires %s=true", EnvServiceControl, EnvServiceManagement)
	}
	if c.ServiceEnabled && len(c.Services.Allowed) == 0 {
		return fmt.Errorf("%s requires %s", EnvServiceManagement, EnvServiceAllowlist)
	}
	if !c.ServiceEnabled && len(c.Services.Allowed) > 0 {
		return fmt.Errorf("%s is set but %s is not true", EnvServiceAllowlist, EnvServiceManagement)
	}
	for _, unit := range c.Services.Allowed {
		if err := agentv1.ValidateServiceName(unit); err != nil {
			return fmt.Errorf("%s entry %q: %w", EnvServiceAllowlist, unit, err)
		}
	}
	return nil
}

// MaxControllerKeys is how many controller keys an agent pins at once: the
// current one, plus the next one during a rotation.
const MaxControllerKeys = 2

// loadControllerKeys parses one or two keys separated by commas or
// whitespace (so a file may hold one key per line).
func loadControllerKeys(getenv func(string) string) ([]ed25519.PublicKey, error) {
	raw, err := valueOrFile(getenv, EnvControllerPublicKey, EnvControllerPublicKeyFile, false)
	if err != nil || raw == "" {
		return nil, err
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
	if len(fields) > MaxControllerKeys {
		return nil, fmt.Errorf("controller public key: at most %d keys (current and next)", MaxControllerKeys)
	}
	keys := make([]ed25519.PublicKey, 0, len(fields))
	for _, field := range fields {
		key, err := agentv1.ParsePublicKey(field)
		if err != nil {
			return nil, fmt.Errorf("controller public key: %w", err)
		}
		for _, existing := range keys {
			if existing.Equal(key) {
				return nil, errors.New("controller public key: the same key is listed twice")
			}
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// valueOrFile reads a value from key or from the file named by fileKey.
// Secret files must not be readable by group or others.
// enrollmentToken reads the one-time token. The operator deletes the token file
// once the agent has registered, so a missing file means no token rather than a
// startup failure; every other problem with the file is still refused.
func enrollmentToken(getenv func(string) string) (string, error) {
	path := strings.TrimSpace(getenv(EnvEnrollmentTokenFile))
	if path != "" && strings.TrimSpace(getenv(EnvEnrollmentToken)) == "" {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
	}
	return valueOrFile(getenv, EnvEnrollmentToken, EnvEnrollmentTokenFile, true)
}

func valueOrFile(getenv func(string) string, key, fileKey string, secret bool) (string, error) {
	value, path := strings.TrimSpace(getenv(key)), strings.TrimSpace(getenv(fileKey))
	if value != "" && path != "" {
		return "", fmt.Errorf("set only one of %s and %s", key, fileKey)
	}
	if path == "" {
		return value, nil
	}
	if secret {
		if err := checkPrivateFile(fileKey, path); err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(path) // #nosec G304 -- operator-configured path.
	if err != nil {
		return "", fmt.Errorf("%s cannot be read", fileKey)
	}
	if len(data) > 4096 {
		return "", fmt.Errorf("%s is too large", fileKey)
	}
	return strings.TrimSpace(string(data)), nil
}

func checkPrivateFile(key, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%s cannot be accessed", key)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("%s must be a non-empty regular file, not a symlink", key)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must not be accessible by group or others (chmod 0600)", key)
	}
	return nil
}

func validLine(value string, maxLength int) bool {
	return value != "" && len(value) <= maxLength && !strings.ContainsAny(value, "\r\n\x00") && strings.TrimSpace(value) == value
}

func parseLevel(value string) (slog.Level, error) {
	switch strings.ToLower(value) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("%s must be debug, info, warn, or error", EnvLogLevel)
}

func parseDuration(key, value string, fallback, maxValue time.Duration) (time.Duration, error) {
	if value == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 || d > maxValue {
		return 0, fmt.Errorf("%s must be a duration between 1ns and %s", key, maxValue)
	}
	return d, nil
}

func parseInt(key, value string, fallback, maxValue int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > maxValue {
		return 0, fmt.Errorf("%s must be an integer between 1 and %d", key, maxValue)
	}
	return n, nil
}

func parseBool(key, value string) (bool, error) {
	b, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", key)
	}
	return b, nil
}
