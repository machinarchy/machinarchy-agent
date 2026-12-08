package ephemeral

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

func TestSecretValuesOnStdinGoOnlyToTheService(t *testing.T) {
	setHome(t)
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
	for name, test := range map[string]struct {
		value string
		sent  bool
	}{"bound": {"hunter2", true}, "swapped": {"other", false}} {
		t.Run(name, func(t *testing.T) {
			request := newRequest(agentv1.ExecActionLaunch)
			request.Privileged = true
			request.Launch = &agentv1.ExecLaunch{Task: agentv1.TaskConfigObserve, Input: input, TimeoutSeconds: 30}
			values, err := configv1.EncodeSecretValues([]configv1.SecretValue{{ID: ref.ID, Version: 1, Value: []byte(test.value)}})
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := agentv1.AppendExecSecrets(seal(t, request), values)
			if err != nil {
				t.Fatal(err)
			}
			code := 0
			client, received := fakeService(t, &agentv1.ExecReply{ProtocolVersion: 1, ExecutorVersion: "v-root",
				CommandID: request.CommandID, State: agentv1.ExecStateExited, ExitCode: &code})
			send(t, stdin, func(e *executor) { e.privileged = client })
			// The fake reads once; the envelope and the values are one write.
			lines := strings.Split(strings.TrimSuffix(string(<-received), "\n"), "\n")
			if (len(lines) == 2) != test.sent || (test.sent && lines[1] != string(values)) {
				t.Fatalf("the service got %d lines", len(lines))
			}
		})
	}
	// Nothing but the service takes values.
	request := execRequest("true")
	stdin, err := agentv1.AppendExecSecrets(seal(t, request), []byte(`{"values":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	reply := send(t, stdin)
	if reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalInvalidRequest {
		t.Fatalf("unprivileged run with values: %+v", reply)
	}
}
