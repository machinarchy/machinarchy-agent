package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

type source struct {
	message []byte
	err     error
	asked   chan string
}

func (s source) Secrets(_ context.Context, commandID string) ([]byte, error) {
	s.asked <- commandID
	return s.message, s.err
}

type capturing struct {
	mu      sync.Mutex
	secrets []byte
	sent    chan struct{}
}

func (c *capturing) Forward(_ context.Context, _ []byte, _ string, secrets []byte) (agentv1.ExecReply, error) {
	c.mu.Lock()
	c.secrets = secrets
	c.mu.Unlock()
	c.sent <- struct{}{}
	code := 0
	return agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: &code, Output: json.RawMessage(`{"items":[]}`)}, nil
}

func TestSecretValuesAreFetchedForwardedAndNeverStored(t *testing.T) {
	ref := configv1.SecretRef{ID: "0b6c2a8e-1f4d-4c3a-9a51-7d2e8f90ab12", Version: 1}
	binding, err := configv1.BindSecret(ref, []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Secrets: []configv1.SecretBinding{binding},
		Items: []configv1.TaskItem{{ID: "a", Type: "file", Spec: json.RawMessage(`{}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	message := func(value string) []byte {
		encoded, err := configv1.EncodeSecretValues([]configv1.SecretValue{{ID: ref.ID, Version: 1, Value: []byte(value)}})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	for name, test := range map[string]struct {
		source source
		want   []byte
	}{
		"delivered": {source{message: message("hunter2")}, message("hunter2")},
		"swapped":   {source{message: message("other")}, nil},
		"refused":   {source{err: errors.New("not authorized")}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			asked := make(chan string, 1)
			test.source.asked = asked
			forwarded := &capturing{sent: make(chan struct{}, 1)}
			h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged, o.Secrets = forwarded, test.source })
			cmd := privileged("op-1", agentv1.TaskConfigObserve)
			cmd.Input = input
			h.forwardCommand(cmd)
			select {
			case <-forwarded.sent:
			case <-time.After(5 * time.Second):
				t.Fatal("not forwarded")
			}
			if got := <-asked; got != cmd.CommandID {
				t.Fatalf("asked for %q", got)
			}
			forwarded.mu.Lock()
			defer forwarded.mu.Unlock()
			if !bytes.Equal(forwarded.secrets, test.want) {
				t.Fatalf("forwarded %d bytes of secrets", len(forwarded.secrets))
			}
			h.stop()
			data, err := os.ReadFile(h.path)
			// "aHVudGVyMg" is the value in base64.
			if err != nil || strings.Contains(string(data), "hunter2") || strings.Contains(string(data), "aHVudGVyMg") {
				t.Fatalf("state holds the value: %v", err)
			}
		})
	}
}
