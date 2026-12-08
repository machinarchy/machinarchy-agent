//go:build linux

package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

const (
	unitDir = "/etc/systemd/system/"
	sleeper = "[Service]\nExecStart=/bin/sleep 600\n"
	install = "[Install]\nWantedBy=multi-user.target\n"
)

// writeUnits adds test units and has systemd read them.
func writeUnits(t *testing.T, units map[string]string) {
	t.Helper()
	for name, content := range units {
		write(t, unitDir+name, content, 0o644)
	}
	command(t, systemctl, "daemon-reload")
}

// The provider against the distribution's real systemd: make distro-test.
func TestServiceProviderAsRoot(t *testing.T) {
	if os.Getenv("MACHINARCHY_AGENT_CONTAINER_TEST") != "1" {
		t.Skip("set by make distro-test")
	}
	writeUnits(t, map[string]string{
		"mnh-base.service":    sleeper + install,
		"mnh-needs.service":   "[Unit]\nRequires=mnh-base.service\nAfter=mnh-base.service\n" + sleeper,
		"mnh-rival.service":   "[Unit]\nConflicts=mnh-base.service\n" + sleeper,
		"mnh-static.service":  sleeper,
		"mnh-oneshot.service": "[Service]\nType=oneshot\nExecStart=/bin/true\n",
		"mnh-broken.service":  "[Service]\nType=oneshot\nExecStart=/bin/false\n",
	})
	if err := os.Symlink("mnh-base.service", unitDir+"mnh-alias.service"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/null", unitDir+"mnh-masked.service"); err != nil {
		t.Fatal(err)
	}
	command(t, systemctl, "daemon-reload")
	t.Cleanup(func() { command(t, systemctl, "stop", "mnh-base.service", "mnh-needs.service", "mnh-rival.service") })

	run := func(apply bool, spec map[string]any, fingerprint string) configv1.ItemResult {
		encoded, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		return Run(context.Background(), NewTypes(), Request{
			Apply: apply, Allowed: func(string, string) bool { return true },
			Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
				{ID: "a", Type: configv1.TypeService, Spec: encoded, Fingerprint: fingerprint},
			}},
		}).Items[0]
	}
	apply := func(spec map[string]any) configv1.ItemResult {
		return run(true, spec, run(false, spec, "").Fingerprint)
	}
	spec := func(name, state string) map[string]any { return map[string]any{"name": name, "state": state} }
	want := func(result configv1.ItemResult, status configv1.Status, class configv1.ErrorClass) {
		t.Helper()
		got := configv1.ErrorClass("")
		if result.Error != nil {
			got = result.Error.Class
		}
		if result.Status != status || got != class {
			t.Fatalf("result = %+v %+v, want %s %s", result, result.Error, status, class)
		}
	}
	refused := func(item map[string]any) {
		t.Helper()
		want(run(false, item, ""), configv1.StatusFailed, configv1.ClassPreconditionFailed)
	}

	for _, name := range []string{"mnh-absent.service", "mnh-alias.service", "mnh-masked.service"} {
		refused(spec(name, "running"))
	}
	// A hand-made alias also makes systemd report its target as "indirect".
	if err := os.Remove(unitDir + "mnh-alias.service"); err != nil {
		t.Fatal(err)
	}
	command(t, systemctl, "daemon-reload")
	refused(map[string]any{"name": "mnh-static.service", "enabled": true})
	want(apply(spec("mnh-static.service", "running")), configv1.StatusChanged, "")
	command(t, systemctl, "stop", "mnh-static.service")

	// Starting a unit that conflicts with an active one would stop it.
	want(apply(spec("mnh-base.service", "running")), configv1.StatusChanged, "")
	refused(spec("mnh-rival.service", "running"))
	// Stopping a unit another active one requires would stop that too.
	command(t, systemctl, "start", "mnh-needs.service")
	refused(spec("mnh-base.service", "stopped"))
	command(t, systemctl, "stop", "mnh-needs.service")
	want(apply(spec("mnh-base.service", "stopped")), configv1.StatusChanged, "")

	// A unit that ends at once cannot be running; a failing one is a failure.
	want(apply(spec("mnh-oneshot.service", "running")), configv1.StatusFailed, configv1.ClassVerificationFailed)
	want(apply(spec("mnh-broken.service", "running")), configv1.StatusFailed, configv1.ClassPreconditionFailed)
	want(run(false, spec("mnh-broken.service", "stopped"), ""), configv1.StatusCompliant, "")

	// A changed file of a loaded unit waits for the administrator's
	// daemon-reload. systemd reads an unloaded unit afresh by itself.
	command(t, systemctl, "start", "mnh-base.service")
	write(t, unitDir+"mnh-base.service", sleeper+"Nice=1\n"+install, 0o644)
	refused(spec("mnh-base.service", "running"))
	command(t, systemctl, "daemon-reload")
	want(run(false, spec("mnh-base.service", "running"), ""), configv1.StatusCompliant, "")
	command(t, systemctl, "stop", "mnh-base.service")

	// The service's umask would leave a directory only root can read.
	want(apply(map[string]any{"name": "mnh-base.service", "enabled": true}), configv1.StatusChanged, "")
	info, err := os.Stat(unitDir + "multi-user.target.wants")
	if err != nil || info.Mode().Perm()&0o055 != 0o055 {
		t.Fatalf("wants directory: %v %v", info, err)
	}
	want(apply(map[string]any{"name": "mnh-base.service", "enabled": false}), configv1.StatusChanged, "")
}
