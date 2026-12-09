package rootexec

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

func catalogFor(input string, change ...func(*agentv1.Catalog)) *agentv1.Catalog {
	now := time.Now().UTC()
	catalog := &agentv1.Catalog{
		ProtocolVersion: 1, CatalogID: "cat-1", AgentID: "agent-1", HostID: "host-1", AssignmentID: "asg-1", Revision: 1,
		IssuedAt: now, ExpiresAt: now.Add(6 * time.Hour), IntervalSeconds: 24 * 3600, TimeoutMillis: 30_000, Input: json.RawMessage(input),
	}
	for _, apply := range change {
		apply(catalog)
	}
	return catalog
}

// plannedInput returns the catalog input of one file item. A catalog carries no
// fingerprint: it is an approved desired state, not a plan (ADR-0015 D9).
func plannedInput(t *testing.T, _ *host, target, content string) string {
	t.Helper()
	return configInput(t, fileItem(t, "in", target, content))
}

func TestCatalogRunsUnderItsOwnSignatureAndExpiry(t *testing.T) {
	h, root := configHost(t)
	target := filepath.Join(root, "app.conf")
	h.config("allow", "config.observe file "+root+"/\nconfig.apply file "+target+"\n")
	input := plannedInput(t, h, target, "from-catalog")

	reply := h.send(seal(t, controllerKey, agentv1.KindCatalog, catalogFor(input)), agentv1.TaskConfigApply)
	if items := results(t, reply); items[0].Status != configv1.StatusChanged {
		t.Fatalf("run = %+v", items)
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "from-catalog" {
		t.Fatalf("content = %q, %v", content, err)
	}

	// Whoever asks, a catalog is applied at most twice per interval: the slot
	// is recorded, and a second request in it is a replay.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	again := h.send(seal(t, controllerKey, agentv1.KindCatalog, catalogFor(input)), agentv1.TaskConfigApply)
	if again.Refusal == nil || again.Refusal.Code != agentv1.RefusalReplayed {
		t.Fatalf("second run in the slot = %+v", again)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("a replayed catalog ran")
	}
}

func TestCatalogRefusals(t *testing.T) {
	h, root := configHost(t)
	target := filepath.Join(root, "app.conf")
	h.config("allow", "config.observe file "+root+"/\nconfig.apply file "+target+"\n")
	input := plannedInput(t, h, target, "x")
	other := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 7))
	now := time.Now().UTC()
	for name, test := range map[string]struct {
		envelope []byte
		code     string
	}{
		"expired": {seal(t, controllerKey, agentv1.KindCatalog, catalogFor(input, func(c *agentv1.Catalog) {
			c.IssuedAt, c.ExpiresAt = now.Add(-2*time.Hour), now.Add(-time.Minute)
		})), agentv1.RefusalExpired},
		"another host":   {seal(t, controllerKey, agentv1.KindCatalog, catalogFor(input, func(c *agentv1.Catalog) { c.HostID = "host-2" })), agentv1.RefusalWrongTarget},
		"another signer": {seal(t, other, agentv1.KindCatalog, catalogFor(input)), agentv1.RefusalBadSignature},
		"issued in the future": {seal(t, controllerKey, agentv1.KindCatalog, catalogFor(input, func(c *agentv1.Catalog) {
			c.IssuedAt, c.ExpiresAt = now.Add(time.Hour), now.Add(2*time.Hour)
		})), agentv1.RefusalClockSkew},
		"secret bindings": {seal(t, controllerKey, agentv1.KindCatalog, catalogFor(
			`{"fingerprintKey":"AwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwM=","items":[{"id":"a","type":"file","spec":{}}],"secrets":[{"id":"0b6c2a8e-1f4d-4c3a-9a51-7d2e8f90ab12","version":1,"salt":"c2FsdC1zYWx0LXNhbHQtMQ==","digest":"sha256:`+
				"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"+`"}]}`)), agentv1.RefusalInvalidRequest},
	} {
		reply := h.send(test.envelope, agentv1.TaskConfigApply)
		if reply.Refusal == nil || reply.Refusal.Code != test.code {
			t.Errorf("%s: %+v, want %s", name, reply, test.code)
		}
	}
	// The host's allow list still decides which tasks a catalog may run.
	h.config("allow", "config.observe file "+root+"/\n")
	reply := h.send(seal(t, controllerKey, agentv1.KindCatalog, catalogFor(input, func(c *agentv1.Catalog) { c.CatalogID = "cat-2" })), agentv1.TaskConfigApply)
	if reply.Refusal == nil || reply.Refusal.Code != agentv1.CodeTaskNotAllowed {
		t.Fatalf("not allowed: %+v", reply)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("a refused catalog wrote the file")
	}
}

// A catalog is an approved desired state: it repairs any drift, not only the
// one a plan observed, and refuses an input that pins a fingerprint (ADR-0015 D9).
func TestCatalogRepairsAnyDriftAndRefusesFingerprints(t *testing.T) {
	h, root := configHost(t)
	target := filepath.Join(root, "app.conf")
	h.config("allow", "config.observe file "+root+"/\nconfig.apply file "+target+"\n")
	if err := os.WriteFile(target, []byte("edited by hand"), 0o600); err != nil {
		t.Fatal(err)
	}
	pinned := plannedInput(t, h, target, "approved")
	item := fileItem(t, "in", target, "approved")
	item.Fingerprint = "sha256:" + strings.Repeat("a", 64)
	reply := h.send(seal(t, controllerKey, agentv1.KindCatalog, catalogFor(configInput(t, item))), agentv1.TaskConfigApply)
	if reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalInvalidRequest {
		t.Fatalf("catalog with a fingerprint: %+v", reply)
	}
	reply = h.send(seal(t, controllerKey, agentv1.KindCatalog, catalogFor(pinned)), agentv1.TaskConfigApply)
	if items := results(t, reply); items[0].Status != configv1.StatusChanged {
		t.Fatalf("run = %+v", items)
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "approved" {
		t.Fatalf("content = %q, %v", content, err)
	}
}
