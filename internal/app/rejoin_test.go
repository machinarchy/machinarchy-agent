package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/config"
	"github.com/machinarchy/machinarchy-agent/internal/fakecontroller"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func (e *env) stored(t *testing.T) state.Document {
	t.Helper()
	store, err := state.Open(e.stateFile)
	if err != nil {
		t.Fatal(err)
	}
	return store.Snapshot()
}

// joinedAndRevoked leaves a stopped agent that joined once and was revoked
// afterwards, with an operation of that identity still in its state file.
func (e *env) joinedAndRevoked(t *testing.T, mutate func(*config.Config)) (string, state.Document) {
	t.Helper()
	r := e.start(e.config(mutate))
	agentID := e.waitServing(t)
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	e.controller.Revoke(agentID)
	return agentID, e.stored(t)
}

// waitRejoined waits for a second identity and proves that it takes work.
func (e *env) waitRejoined(t *testing.T, old string) string {
	t.Helper()
	ctx := timeout(t, 20*time.Second)
	for {
		for _, id := range e.controller.Agents() {
			if id == old {
				continue
			}
			op, err := e.controller.Request(ctx, id, agentv1.CapabilityRuntimeInfo, map[string]any{}, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.controller.Await(ctx, op, agentv1.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			return id
		}
		select {
		case <-ctx.Done():
			t.Fatal("the agent did not join with a new key")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func wantExit(t *testing.T, r *running, want error) {
	t.Helper()
	select {
	case err := <-r.done:
		r.cancel = nil
		if !errors.Is(err, want) || !NeedsOperator(err) {
			t.Fatalf("Run() = %v, want %v", err, want)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the agent kept running")
	}
}

// A revoked agent that has a token joins with a new key, over a new
// connection: the controller demands the matching client certificate.
func TestRevokedAgentWithTokenJoinsWithNewKey(t *testing.T) {
	serverTLS, caPEM, err := fakecontroller.NewTLS()
	if err != nil {
		t.Fatal(err)
	}
	controller, err := fakecontroller.Start(t.Context(), controllerKey(1), enrollmentToken,
		fakecontroller.WithTLS(serverTLS), fakecontroller.WithRequiredClientCert())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(controller.Close)
	e := &env{t: t, controller: controller, stateFile: filepath.Join(t.TempDir(), "state", "state.json")}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	secure := func(c *config.Config) { c.Environment, c.Server.CAFile = config.Production, caFile }
	old, before := e.joinedAndRevoked(t, secure)
	if len(before.Operations) == 0 {
		t.Fatal("test needs an operation of the old identity")
	}

	r := e.start(e.config(secure))
	agentID := e.waitRejoined(t, old)
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	after := e.stored(t)
	if bytes.Equal(before.AgentKeySeed, after.AgentKeySeed) || after.Identity == nil || after.Identity.AgentID != agentID {
		t.Fatalf("identity after rejoin = %+v", after.Identity)
	}
	for id := range before.Operations {
		if after.Operations[id] != nil {
			t.Fatalf("operation %s of the old identity was kept", id)
		}
	}
}

// The token is usually gone by the time of a revocation: the key is replaced
// when the identity is refused, so a token configured later works.
func TestTokenConfiguredAfterRevocationJoins(t *testing.T) {
	e := newEnv(t)
	noToken := func(c *config.Config) { c.EnrollmentToken = "" }
	old, before := e.joinedAndRevoked(t, nil)
	wantExit(t, e.start(e.config(noToken)), ErrReenrollmentRequired)
	refused := e.stored(t)
	if refused.Identity != nil || bytes.Equal(before.AgentKeySeed, refused.AgentKeySeed) {
		t.Fatal("the refused identity or its key was kept")
	}
	e.start(e.config(nil))
	e.waitRejoined(t, old)
}

func TestRevokedAgentWithRefusedTokenStops(t *testing.T) {
	e := newEnv(t)
	_, before := e.joinedAndRevoked(t, nil)
	wrong := func(c *config.Config) { c.EnrollmentToken = strings.Repeat("w", 40) }

	wantExit(t, e.start(e.config(wrong)), ErrEnrollmentRejected)
	first := e.stored(t)
	if bytes.Equal(before.AgentKeySeed, first.AgentKeySeed) {
		t.Fatal("the revoked key was kept")
	}
	wantExit(t, e.start(e.config(wrong)), ErrEnrollmentRejected)
	if !bytes.Equal(first.AgentKeySeed, e.stored(t).AgentKeySeed) {
		t.Fatal("a new key was made at the next start")
	}
}

// A network error never costs the key.
func TestUnreachableControllerKeepsKey(t *testing.T) {
	e := newEnv(t)
	r := e.start(e.config(nil))
	e.waitServing(t)
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	before := e.stored(t)
	e.controller.Stop()
	r = e.start(e.config(nil))
	time.Sleep(1500 * time.Millisecond)
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	after := e.stored(t)
	if after.Identity == nil || !bytes.Equal(before.AgentKeySeed, after.AgentKeySeed) {
		t.Fatal("identity or key changed without an answer from the controller")
	}
}
