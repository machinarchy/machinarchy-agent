//go:build linux

package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

const (
	harnessUnit  = "mnh-harness.service"
	harnessGroup = "mnh-extra"
)

// harnessCase is one target of an item type, run through the provider as a
// real host has it. Specs are applied in order.
type harnessCase struct {
	name  string
	specs []map[string]any
}

// harnessCases lists the cases of every item type, below an empty directory
// that only root can write. A type without cases fails the harness.
var harnessCases = map[string]func(dir string) []harnessCase{
	configv1.TypeDirectory: func(dir string) []harnessCase {
		path := filepath.Join(dir, "app")
		return []harnessCase{{name: "create, change, remove", specs: []map[string]any{
			{"path": path},
			{"path": path, "owner": "nobody", "mode": "0700"},
			{"path": path, "state": "absent"},
		}}}
	},
	// The test needs packageRepository first.
	configv1.TypePackage: func(string) []harnessCase {
		return []harnessCase{{name: "install, remove, install", specs: []map[string]any{
			{"name": "mnh-app"},
			{"name": "mnh-app", "state": "absent"},
			{"name": "mnh-app"},
		}}}
	},
	// The test needs harnessUnit first.
	configv1.TypeService: func(string) []harnessCase {
		up := map[string]any{"name": harnessUnit, "state": "running", "enabled": true}
		return []harnessCase{{name: "start, stop, start", specs: []map[string]any{
			up, {"name": harnessUnit, "state": "stopped", "enabled": false}, up,
		}}}
	},
	// The user case needs harnessGroup first; it removes what it makes.
	configv1.TypeGroup: func(string) []harnessCase {
		group := map[string]any{"name": "mnh-team"}
		return []harnessCase{{name: "create, remove, create", specs: []map[string]any{
			group, {"name": "mnh-team", "state": "absent"}, group,
		}}}
	},
	configv1.TypeUser: func(string) []harnessCase {
		user := map[string]any{"name": "mnh-user", "shell": "/bin/sh", "comment": "Harness"}
		return []harnessCase{{name: "create, change, remove", specs: []map[string]any{
			user,
			{"name": "mnh-user", "groups": []string{harnessGroup}, "shell": "/usr/sbin/nologin", "comment": "Changed"},
			{"name": "mnh-user", "groups": []string{}},
			{"name": "mnh-user", "state": "absent"},
		}}}
	},
	configv1.TypeFile: func(dir string) []harnessCase {
		path := filepath.Join(dir, "app.conf")
		return []harnessCase{{name: "create, change, remove", specs: []map[string]any{
			{"path": path, "content": "v1\n"},
			{"path": path, "content": "v2\n", "mode": "0600"},
			{"path": path, "state": "absent"},
		}}}
	},
}

// TestProvidersTwice applies every provider twice on this distribution: the
// first apply changes the host, the second changes nothing. It changes the
// host, so it runs only in a disposable container: make distro-test.
func TestProvidersTwice(t *testing.T) {
	if os.Getenv("MACHINARCHY_AGENT_CONTAINER_TEST") != "1" {
		t.Skip("set by make distro-test")
	}
	if os.Geteuid() != 0 {
		t.Fatal("needs root")
	}
	types := NewTypes()
	for itemType := range types {
		if harnessCases[itemType] == nil {
			t.Errorf("item type %q has no harness cases", itemType)
		}
	}
	packageRepository(t)
	writeUnits(t, map[string]string{harnessUnit: sleeper + install})
	command(t, groupadd, "--", harnessGroup)
	for itemType, cases := range harnessCases {
		dir, err := os.MkdirTemp("/etc", "harness-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, c := range cases(dir) {
			t.Run(itemType+"/"+c.name, func(t *testing.T) {
				for step, spec := range c.specs {
					applyTwice(t, types, itemType, step, spec)
				}
			})
		}
	}
}

func applyTwice(t *testing.T, types Types, itemType string, step int, spec map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	run := func(apply bool, fingerprint string, want configv1.Status) configv1.ItemResult {
		t.Helper()
		result := Run(context.Background(), types, Request{
			Apply: apply, Allowed: func(string, string) bool { return true },
			Grantable: func(string) bool { return true },
			Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
				{ID: "a", Type: itemType, Spec: encoded, Fingerprint: fingerprint},
			}},
		}).Items[0]
		if result.Status != want {
			t.Fatalf("step %d: result = %+v %+v, want %s", step, result, result.Error, want)
		}
		return result
	}
	plan := run(false, "", configv1.StatusDrifted)
	run(true, plan.Fingerprint, configv1.StatusChanged)
	// The same plan again (provider contract §2 rule 5).
	run(true, plan.Fingerprint, configv1.StatusUnchanged)
	if got := run(false, "", configv1.StatusCompliant); len(got.Changes) != 0 {
		t.Fatalf("step %d: changes remain: %+v", step, got.Changes)
	}
}
