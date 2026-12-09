package agentv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Catalogs (ADR-0015). A catalog is the approved configuration of one
// assignment for one host, signed by the controller as its own object with its
// own short expiry. An agent that enables local convergence keeps it and
// re-applies it on a schedule; the root executor service verifies it on every
// run and refuses it after ExpiresAt. It is not a command with a longer life.

const (
	// KindCatalog is the signed body kind of a Catalog.
	KindCatalog Kind = "catalog"

	// CommandCatalogInstall stores or replaces a catalog. Its input is the
	// signed catalog envelope.
	CommandCatalogInstall CommandType = "catalog.install"
	// CommandCatalogRemove forgets a catalog. Its input is CatalogRemoveInput.
	CommandCatalogRemove CommandType = "catalog.remove"

	// CapabilityCatalogInstall and CapabilityCatalogRemove name the results of
	// those commands.
	CapabilityCatalogInstall = "catalog.install"
	CapabilityCatalogRemove  = "catalog.remove"

	// MaxCatalogLifetime bounds how long a catalog may be applied without a
	// new one from the controller. It is the window in which a withdrawn
	// approval can still be acted on by an offline host.
	MaxCatalogLifetime = 24 * time.Hour
	// MinCatalogInterval and MaxCatalogInterval bound the re-apply cadence.
	MinCatalogInterval = 5 * time.Minute
	MaxCatalogInterval = 24 * time.Hour
	// MaxCatalogBytes bounds the encoded input of a catalog.
	MaxCatalogBytes = 64 << 10
	// MaxCatalogsPerAgent bounds the catalogs one agent keeps.
	MaxCatalogsPerAgent = 4
)

// Codes of catalog commands, in Result.Code.
const (
	// CodeLocalConvergenceDisabled: this agent does not run catalogs (the
	// default).
	CodeLocalConvergenceDisabled = "local_convergence_disabled"
	// CodeCatalogStale: a catalog of the same assignment with an equal or newer
	// revision is already held.
	CodeCatalogStale = "catalog_stale"
	// CodeCatalogUnusable: the catalog is signed but cannot be run here, for
	// example because its input holds secret references.
	CodeCatalogUnusable = "catalog_unusable"
)

// Catalog is the signed body of KindCatalog. Input is a configv1.TaskInput of
// a config.apply task without secret bindings; agentv1 does not import
// configv1, so the receivers decode and check it.
type Catalog struct {
	ProtocolVersion int `json:"protocol_version"`
	// CatalogID names this revision of this assignment on this host.
	CatalogID    string `json:"catalog_id"`
	AgentID      string `json:"agent_id"`
	HostID       string `json:"host_id"`
	AssignmentID string `json:"assignment_id"`
	// Revision grows with every change of the assignment; a catalog replaces
	// one of the same assignment only if its revision is higher.
	Revision        int64           `json:"revision"`
	IssuedAt        time.Time       `json:"issued_at"`
	ExpiresAt       time.Time       `json:"expires_at"`
	IntervalSeconds int64           `json:"interval_seconds"`
	TimeoutMillis   int64           `json:"timeout_ms"`
	Input           json.RawMessage `json:"input"`
}

// Interval is the re-apply cadence.
func (c *Catalog) Interval() time.Duration { return time.Duration(c.IntervalSeconds) * time.Second }

// Validate checks the static shape.
func (c *Catalog) Validate() error {
	if err := validVersion(c.ProtocolVersion); err != nil {
		return err
	}
	timeout := time.Duration(c.TimeoutMillis) * time.Millisecond
	switch {
	case !ValidIdentifier(c.CatalogID), !ValidIdentifier(c.AgentID), !ValidIdentifier(c.HostID), !ValidIdentifier(c.AssignmentID):
		return errors.New("catalog identifiers are invalid")
	case c.Revision < 1:
		return errors.New("catalog revision is invalid")
	case c.IssuedAt.IsZero() || !c.ExpiresAt.After(c.IssuedAt):
		return errors.New("catalog validity window is invalid")
	case c.ExpiresAt.Sub(c.IssuedAt) > MaxCatalogLifetime:
		return fmt.Errorf("catalog lifetime exceeds %s", MaxCatalogLifetime)
	case c.Interval() < MinCatalogInterval || c.Interval() > MaxCatalogInterval:
		return errors.New("catalog interval is out of range")
	case timeout <= 0 || timeout > MaxOperationTimeout || timeout >= c.Interval():
		return errors.New("catalog timeout is out of range")
	case len(c.Input) == 0 || len(c.Input) > MaxCatalogBytes || !json.Valid(c.Input):
		return errors.New("catalog input must be a JSON value within the size limit")
	}
	return nil
}

// ValidateAt checks the catalog is for this agent and host and valid at now.
func (c *Catalog) ValidateAt(agentID, hostID string, now time.Time) error {
	switch {
	case c.AgentID != agentID:
		return errors.New("catalog is addressed to another agent")
	case c.HostID != hostID:
		return errors.New("catalog is addressed to another host")
	case c.IssuedAt.After(now.Add(MaxClockSkew)):
		return errors.New("catalog is issued in the future")
	case !c.ExpiresAt.After(now):
		return errors.New("catalog has expired")
	}
	return nil
}

// RunSlot is the ledger slot of a run at now: a catalog is run at most twice
// per interval whatever the caller asks, so a caller that is not the scheduler
// cannot make the root service apply it in a loop. It returns the slot's
// command ID and its end.
func (c *Catalog) RunSlot(now time.Time) (commandID string, end time.Time) {
	width := c.Interval() / 2
	n := now.Unix() / int64(width.Seconds())
	commandID = fmt.Sprintf("%s-s%d", c.CatalogID, n)
	return commandID, time.Unix((n+1)*int64(width.Seconds()), 0)
}

// CatalogRemoveInput is the input of catalog.remove.
type CatalogRemoveInput struct {
	CatalogID string `json:"catalog_id"`
}

// Validate checks the identifier.
func (i *CatalogRemoveInput) Validate() error {
	if !ValidIdentifier(i.CatalogID) {
		return errors.New("catalog ID is invalid")
	}
	return nil
}
