package rootexec

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

const (
	secretValue = "hunter2-never-stored"
	secretID    = "0b6c2a8e-1f4d-4c3a-9a51-7d2e8f90ab12"
)

func TestSecretContentIsUsedOnlyWhenItMatches(t *testing.T) {
	h, root := configHost(t)
	target := filepath.Join(root, "password")
	h.config("allow", "config.observe file "+root+"/\nconfig.apply file "+root+"/\n")
	ref := configv1.SecretRef{ID: secretID, Version: 1}
	// The item of fileItem, with its content from the secret and no mode.
	item := fileItem(t, "pw", target, "")
	var spec configv1.FileSpec
	if err := json.Unmarshal(item.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	spec.Content, spec.ContentFrom = nil, &configv1.ContentFrom{Secret: ref}
	var err error
	if item.Spec, err = json.Marshal(spec); err != nil {
		t.Fatal(err)
	}
	binding, err := configv1.BindSecret(ref, []byte(secretValue))
	if err != nil {
		t.Fatal(err)
	}
	values := func(value string) []byte {
		message, err := configv1.EncodeSecretValues([]configv1.SecretValue{{ID: ref.ID, Version: 1, Value: []byte(value)}})
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	run := func(task string, secrets []byte, item configv1.TaskItem) configv1.ItemResult {
		var input configv1.TaskInput
		if err := json.Unmarshal([]byte(configInput(t, item)), &input); err != nil {
			t.Fatal(err)
		}
		input.Secrets = []configv1.SecretBinding{binding}
		encoded, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reply, err := h.client.Forward(ctx, seal(t, controllerKey, agentv1.KindCommand, command(task, string(encoded))), task, secrets)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(reply.Output), "hunter2") {
			t.Fatalf("the reply holds the value: %s", reply.Output)
		}
		return results(t, reply)[0]
	}
	for name, secrets := range map[string][]byte{"none": nil, "swapped": values("attacker's"), "garbage": []byte("hunter2")} {
		got := run(agentv1.TaskConfigObserve, secrets, item)
		if got.Error == nil || got.Error.Class != configv1.ClassSecretUnavailable {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	planned := run(agentv1.TaskConfigObserve, values(secretValue), item)
	if planned.Status != configv1.StatusDrifted {
		t.Fatalf("observe = %+v", planned)
	}
	item.Fingerprint = planned.Fingerprint
	if applied := run(agentv1.TaskConfigApply, values(secretValue), item); applied.Status != configv1.StatusChanged {
		t.Fatalf("apply = %+v", applied)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != secretValue {
		t.Fatalf("content not written: %v", err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	// Nothing the service keeps holds the value.
	err = filepath.WalkDir(h.service.stateDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), "hunter2") {
			t.Errorf("%s holds the value", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
