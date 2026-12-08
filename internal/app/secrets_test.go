package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/config"
	"github.com/machinarchy/machinarchy-agent/internal/fakecontroller"
)

// Values come only over a connection that presented the client certificate, for
// a command the controller knows.
func TestAgentFetchesSecretValues(t *testing.T) {
	serverTLS, caPEM, err := fakecontroller.NewTLS()
	if err != nil {
		t.Fatal(err)
	}
	controller, err := fakecontroller.Start(context.Background(), controllerKey(1), enrollmentToken,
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
	agent, err := New(e.config(func(c *config.Config) {
		c.Environment = config.Production
		c.Server.CAFile = caFile
	}), "test", testLogger(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- agent.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	e.waitServing(t)

	const message = `{"values":[]}`
	controller.SetSecrets("command-1", []byte(message))
	source := &secretSource{agent: agent, client: *agent.client.Load()}
	// A renewal may replace the lease between reading and using it.
	var got []byte
	for range 3 {
		if got, err = source.Secrets(timeout(t, 5*time.Second), "command-1"); err == nil {
			break
		}
	}
	if err != nil || string(got) != message {
		t.Fatalf("Secrets() = %q, %v", got, err)
	}
	if _, err := source.Secrets(timeout(t, 5*time.Second), "command-2"); err == nil {
		t.Fatal("values of an unknown command were returned")
	}
}
