package transport_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/fakecontroller"
	"github.com/machinarchy/machinarchy-agent/internal/transport"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

// A server that requires the certificate accepts the registration only when
// the certificate holds the key the signed request names.
func TestRegisterWithRequiredClientCertificate(t *testing.T) {
	const token = "enroll-0123456789abcdef0123456789abcdef"
	serverTLS, caPEM, err := fakecontroller.NewTLS()
	if err != nil {
		t.Fatal(err)
	}
	controller, err := fakecontroller.Start(context.Background(), testKey(1), token,
		fakecontroller.WithTLS(serverTLS), fakecontroller.WithRequiredClientCert())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(controller.Close)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	agent := testKey(2)
	request, err := agentv1.Seal(agent, agentv1.KindRegisterRequest, &agentv1.RegisterRequest{
		ProtocolVersion: agentv1.ProtocolVersion, RequestID: "request-0001", EnrollmentToken: token,
		AgentPublicKey: agent.Public().(ed25519.PublicKey), AgentVersion: "test", Hostname: "host", OS: "linux", Architecture: "amd64",
		Capabilities: []string{agentv1.CapabilityRuntimeInfo}, SentAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		certificate ed25519.PrivateKey
		accepted    bool
	}{
		"no certificate":  {nil, false},
		"another key":     {testKey(3), false},
		"the agent's key": {agent, true},
	} {
		t.Run(name, func(t *testing.T) {
			client, err := transport.Dial(transport.Options{ServerURL: controller.URL(), CAFile: caFile, IdentityKey: tc.certificate})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var rejected transport.RejectedError
			// Wait for the connection so a refusal is the server's answer.
			for !client.Connected() && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
			}
			_, err = client.Register(ctx, request)
			if tc.accepted && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !tc.accepted && !errors.As(err, &rejected) {
				t.Fatalf("want rejection, got %v", err)
			}
		})
	}
}
