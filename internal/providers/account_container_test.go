//go:build linux

package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// The providers against the distribution's real account tools: make
// distro-test.
func TestAccountProvidersAsRoot(t *testing.T) {
	if os.Getenv("MACHINARCHY_AGENT_CONTAINER_TEST") != "1" {
		t.Skip("set by make distro-test")
	}
	types := NewTypes()
	run := func(itemType string, apply bool, spec, fingerprint string) configv1.ItemResult {
		t.Helper()
		return Run(context.Background(), types, Request{
			Apply: apply, Allowed: func(string, string) bool { return true },
			Grantable: func(string) bool { return true },
			Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
				{ID: "a", Type: itemType, Spec: json.RawMessage(spec), Fingerprint: fingerprint},
			}},
		}).Items[0]
	}
	apply := func(itemType, spec string) {
		t.Helper()
		plan := run(itemType, false, spec, "")
		if plan.Status != configv1.StatusDrifted {
			t.Fatalf("%s: plan %+v %+v", spec, plan, plan.Error)
		}
		if got := run(itemType, true, spec, plan.Fingerprint); got.Status != configv1.StatusChanged {
			t.Fatalf("%s: apply %+v %+v", spec, got, got.Error)
		}
	}
	refused := func(itemType, spec string, class configv1.ErrorClass) {
		t.Helper()
		if got := run(itemType, false, spec, ""); got.Error == nil || got.Error.Class != class {
			t.Fatalf("%s: %+v %+v, want %s", spec, got, got.Error, class)
		}
	}
	output := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).Output()
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return strings.TrimSpace(string(out))
	}

	apply(configv1.TypeGroup, `{"name":"mnh-staff","gid":4100}`)
	apply(configv1.TypeUser, `{"name":"mnh-app","uid":4101,"group":"mnh-staff","home":"/srv/mnh-app","shell":"/usr/sbin/nologin","comment":"App, test"}`)
	if got := output(getent, "passwd", "mnh-app"); got != "mnh-app:x:4101:4100:App, test:/srv/mnh-app:/usr/sbin/nologin" {
		t.Fatalf("passwd: %q", got)
	}
	if _, err := os.Stat("/srv/mnh-app"); !os.IsNotExist(err) {
		t.Fatalf("a home was made: %v", err)
	}
	// The password is locked.
	shadow := output(getent, "shadow", "mnh-app")
	if hash := strings.Split(shadow, ":")[1]; !strings.HasPrefix(hash, "!") && !strings.HasPrefix(hash, "*") {
		t.Fatalf("the new account has a usable password field")
	}
	refused(configv1.TypeGroup, `{"name":"mnh-staff","state":"absent"}`, configv1.ClassPreconditionFailed)

	// A running process keeps the user.
	sleeper := exec.Command("/bin/sleep", "600")
	sleeper.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 4101, Gid: 4100}}
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	refused(configv1.TypeUser, `{"name":"mnh-app","state":"absent"}`, configv1.ClassPreconditionFailed)
	if err := sleeper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = sleeper.Wait()

	apply(configv1.TypeUser, `{"name":"mnh-app","state":"absent"}`)
	apply(configv1.TypeGroup, `{"name":"mnh-staff","state":"absent"}`)
	refused(configv1.TypeUser, `{"name":"root","comment":"changed"}`, configv1.ClassNotAllowed)
	// Rocky Linux has no shadow group; disk is everywhere.
	refused(configv1.TypeGroup, `{"name":"disk","state":"absent"}`, configv1.ClassNotAllowed)
}
