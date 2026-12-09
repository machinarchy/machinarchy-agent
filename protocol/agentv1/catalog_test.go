package agentv1

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleCatalog() *Catalog {
	return &Catalog{
		ProtocolVersion: 1, CatalogID: "cat-1", AgentID: "agent-1", HostID: "host-1", AssignmentID: "asg-1", Revision: 3,
		IssuedAt: fixedTime, ExpiresAt: fixedTime.Add(6 * time.Hour), IntervalSeconds: 900, TimeoutMillis: 300000,
		Input: json.RawMessage(`{"items":[]}`),
	}
}

func TestCatalogValidate(t *testing.T) {
	if err := sampleCatalog().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Catalog){
		"bad id":         func(c *Catalog) { c.CatalogID = "a b" },
		"no revision":    func(c *Catalog) { c.Revision = 0 },
		"no window":      func(c *Catalog) { c.ExpiresAt = c.IssuedAt },
		"too long":       func(c *Catalog) { c.ExpiresAt = c.IssuedAt.Add(MaxCatalogLifetime + time.Second) },
		"short interval": func(c *Catalog) { c.IntervalSeconds = 60 },
		"long interval":  func(c *Catalog) { c.IntervalSeconds = int64(MaxCatalogInterval/time.Second) + 1 },
		"timeout":        func(c *Catalog) { c.TimeoutMillis = 900000 },
		"no input":       func(c *Catalog) { c.Input = nil },
		"huge input":     func(c *Catalog) { c.Input = json.RawMessage(`"` + strings.Repeat("a", MaxCatalogBytes) + `"`) },
		"bad version":    func(c *Catalog) { c.ProtocolVersion = 99 },
	} {
		c := sampleCatalog()
		change(c)
		if c.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCatalogValidateAt(t *testing.T) {
	c := sampleCatalog()
	now := fixedTime.Add(time.Minute)
	if err := c.ValidateAt("agent-1", "host-1", now); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"agent":   c.ValidateAt("agent-2", "host-1", now),
		"host":    c.ValidateAt("agent-1", "host-2", now),
		"future":  c.ValidateAt("agent-1", "host-1", fixedTime.Add(-MaxClockSkew-time.Second)),
		"expired": c.ValidateAt("agent-1", "host-1", c.ExpiresAt),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCatalogSealOpenRejectsOtherKinds(t *testing.T) {
	key := testKey(1)
	raw, err := Seal(key, KindCatalog, sampleCatalog())
	if err != nil {
		t.Fatal(err)
	}
	var out Catalog
	if err := Open(key.Public().(ed25519.PublicKey), KindCatalog, raw, MaxCommandMessageBytes, &out); err != nil || out.Revision != 3 {
		t.Fatalf("open: %v", err)
	}
	// A catalog is never a command, and a command never a catalog.
	var cmd Command
	if Open(key.Public().(ed25519.PublicKey), KindCommand, raw, MaxCommandMessageBytes, &cmd) == nil {
		t.Fatal("a catalog envelope opened as a command")
	}
	if Open(testKey(9).Public().(ed25519.PublicKey), KindCatalog, raw, MaxCommandMessageBytes, &out) == nil {
		t.Fatal("a catalog signed by another key opened")
	}
}

func TestCatalogRunSlotLimitsRuns(t *testing.T) {
	c := sampleCatalog() // 900 s: slots of 450 s
	t0 := time.Unix(450*1000, 0)
	id0, end0 := c.RunSlot(t0)
	id1, _ := c.RunSlot(t0.Add(449 * time.Second))
	id2, _ := c.RunSlot(t0.Add(450 * time.Second))
	if id0 != id1 || id0 == id2 || !end0.Equal(t0.Add(450*time.Second)) {
		t.Fatalf("slots: %s %s %s end %s", id0, id1, id2, end0)
	}
	if !ValidIdentifier(id0) {
		t.Fatalf("slot ID %q is not an identifier", id0)
	}
}

func TestCatalogCommandShapes(t *testing.T) {
	base := *sampleCommand()
	base.Capability, base.TimeoutMillis = "", 0
	good := base
	good.Type, good.Input = CommandCatalogInstall, json.RawMessage(`{"v":1}`)
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Command){
		"capability": func(c *Command) { c.Capability = "config.apply" },
		"privileged": func(c *Command) { c.Privileged, c.HostID = true, "host-1" },
		"no input":   func(c *Command) { c.Input = nil },
		"timeout":    func(c *Command) { c.TimeoutMillis = 1000 },
	} {
		c := good
		change(&c)
		if c.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCatalogResultFields(t *testing.T) {
	done := fixedTime
	r := Result{ProtocolVersion: 1, AgentID: "agent-1", OperationID: "op", Status: StatusSucceeded, AcceptedAt: fixedTime, CompletedAt: &done,
		CatalogID: "cat-1", CatalogRevision: 1}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	r.CatalogRevision = 0
	if r.Validate() == nil {
		t.Fatal("catalog ID without revision accepted")
	}
	r.CatalogID, r.CatalogRevision, r.DroppedResults = "", 0, 1
	if r.Validate() == nil {
		t.Fatal("gap without catalog accepted")
	}
}
