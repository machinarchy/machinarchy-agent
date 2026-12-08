package rootexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/providers"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// configHost serves configuration tasks over a tree the test user owns.
func configHost(t *testing.T, change ...func(*Service, string)) (*host, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	h := newHost(t, func(s *Service) {
		s.types = providers.Types{configv1.TypeFile: providers.FileType(providers.FileOptions{
			Base: root, Owner: uint32(os.Getuid()), Refused: func(string) bool { return false },
		})}
		for _, apply := range change {
			apply(s, root)
		}
	})
	return h, root
}

func fileItem(t *testing.T, id, path, content string) configv1.TaskItem {
	t.Helper()
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroupId(account.Gid)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := json.Marshal(configv1.FileSpec{Path: path, Content: &content, Owner: &account.Username, Group: &group.Name})
	if err != nil {
		t.Fatal(err)
	}
	return configv1.TaskItem{ID: id, Type: configv1.TypeFile, Spec: spec}
}

func configInput(t *testing.T, items ...configv1.TaskItem) string {
	t.Helper()
	input, err := json.Marshal(configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{3}, 32), Items: items})
	if err != nil {
		t.Fatal(err)
	}
	return string(input)
}

func results(t *testing.T, reply agentv1.ExecReply) []configv1.ItemResult {
	t.Helper()
	var output configv1.TaskOutput
	if reply.Refusal != nil || reply.ExitCode == nil || *reply.ExitCode != 0 || reply.TimedOut || reply.Cancelled ||
		json.Unmarshal(reply.Output, &output) != nil {
		t.Fatalf("reply = %+v", reply)
	}
	return output.Items
}

func (h *host) task(task, input string) agentv1.ExecReply {
	return h.send(seal(h.t, controllerKey, agentv1.KindCommand, command(task, input)), task)
}

func TestConfigTasksWriteWithinTheHostScope(t *testing.T) {
	h, root := configHost(t)
	inside, outside := filepath.Join(root, "app.conf"), filepath.Join(root, "other.conf")
	h.config("allow", "config.observe file "+root+"/\nconfig.apply file "+inside+"\n")
	items := []configv1.TaskItem{fileItem(t, "in", inside, "secret-looking-value"), fileItem(t, "out", outside, "x")}

	planned := results(t, h.task(agentv1.TaskConfigObserve, configInput(t, items...)))
	if planned[0].Status != configv1.StatusDrifted || planned[1].Status != configv1.StatusDrifted {
		t.Fatalf("observe = %+v", planned)
	}
	for i := range items {
		items[i].Fingerprint = planned[i].Fingerprint
	}
	applied := results(t, h.task(agentv1.TaskConfigApply, configInput(t, items...)))
	if applied[0].Status != configv1.StatusChanged || applied[1].Error == nil || applied[1].Error.Class != configv1.ClassNotAllowed {
		t.Fatalf("apply = %+v", applied)
	}
	if content, err := os.ReadFile(inside); err != nil || string(content) != "secret-looking-value" {
		t.Fatalf("content = %q, %v", content, err)
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Fatal("an item outside the scope was written")
	}
	// The same plan again, over SSH's kind of request.
	input := configInput(t, items[0])
	again := results(t, h.send(seal(t, controllerKey, agentv1.KindExecRequest, execRequest(agentv1.TaskConfigApply, input)), agentv1.TaskConfigApply))
	if again[0].Status != configv1.StatusUnchanged {
		t.Fatalf("second apply = %+v", again)
	}
	log, err := os.ReadFile(filepath.Join(h.service.stateDir, "exec", "tasks.log"))
	if err != nil || !strings.Contains(string(log), "task=config.apply") ||
		strings.Contains(string(log), "secret-looking") || strings.Contains(string(log), "app.conf") {
		t.Fatalf("task log = %q, %v", log, err)
	}
}

func TestConfigTaskRefusals(t *testing.T) {
	h, root := configHost(t)
	target := filepath.Join(root, "f")
	input := configInput(t, fileItem(t, "a", target, "x"))
	for name, allow := range map[string]string{
		"empty":            "",
		"bare task names":  "config.observe\nconfig.apply\n",
		"other task":       "config.apply file /\n",
		"relative prefix":  "config.observe file etc/\n",
		"unclean prefix":   "config.observe file " + root + "/../\n",
		"double space":     "config.observe file  /\n",
		"missing type":     "config.observe /\n",
		"commented out":    "# config.observe file /\n",
		"other task names": "executor.probe\nexec.run\n",
	} {
		h.config("allow", allow)
		reply := h.task(agentv1.TaskConfigObserve, input)
		if reply.Refusal == nil || reply.Refusal.Code != agentv1.CodeTaskNotAllowed {
			t.Errorf("%s: %+v", name, reply)
		}
	}
	h.config("allow", "config.observe file /\nconfig.apply file /\n")
	for task, bad := range map[string]string{
		agentv1.TaskConfigApply:   input, // no fingerprint
		agentv1.TaskConfigObserve: `{}`,
	} {
		reply := h.task(task, bad)
		if reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalInvalidRequest {
			t.Errorf("%s: %+v", task, reply)
		}
	}
	// An unprivileged signature is never used as root.
	request := command(agentv1.TaskConfigObserve, input)
	request.Privileged, request.HostID = false, ""
	if reply := h.send(seal(t, controllerKey, agentv1.KindCommand, request), agentv1.TaskConfigObserve); reply.Refusal == nil {
		t.Fatalf("unprivileged: %+v", reply)
	}
}

func TestInScope(t *testing.T) {
	lines := []string{"config.apply file /etc/myapp/", "config.apply file /etc/motd", "config.apply file /srv/with space/",
		"config.observe file /", "config.apply package /etc/",
		"config.apply package nginx", "config.apply package web*", "config.apply package lib/", "config.apply file nginx",
		"config.apply service nginx.service", "config.apply service getty@.service", "config.apply service nginx", "config.apply service /etc/",
		"config.apply user app", "config.apply user web*", "config.apply group sudo", "config.apply group /etc/"}
	apply := scopeOf(lines, agentv1.TaskConfigApply)
	for key, want := range map[string]bool{
		"/etc/myapp/a": true, "/etc/myapp/a/b": true, "/etc/motd": true, "/srv/with space/x": true,
		"/etc/myapp": false, "/etc/myappx/a": false, "/etc/motd.d/x": false, "/etc/motdx": false, "/etc/passwd": false,
	} {
		if got := inScope(apply, "file", key); got != want {
			t.Errorf("inScope(%q) = %v", key, got)
		}
	}
	// A package line names exactly one package.
	for key, want := range map[string]bool{"nginx": true, "nginx-full": false, "web": false, "lib": false, "/etc/x": false} {
		if got := inScope(apply, "package", key); got != want {
			t.Errorf("inScope(package %q) = %v", key, got)
		}
	}
	// A service line names exactly one unit.
	for key, want := range map[string]bool{"nginx.service": true, "nginx@a.service": false, "getty@.service": false, "nginx": false} {
		if got := inScope(apply, "service", key); got != want {
			t.Errorf("inScope(service %q) = %v", key, got)
		}
	}
	// A user or group line names exactly one account.
	if !inScope(apply, "user", "app") || inScope(apply, "user", "sudo") || !inScope(apply, "group", "sudo") || inScope(apply, "group", "app") {
		t.Errorf("user and group lines: %+v", apply)
	}
	if inScope(apply, "file", "nginx") || len(apply) != 7 {
		t.Errorf("a line that is no path was kept: %+v", apply)
	}
	if !inScope(scopeOf(lines, agentv1.TaskConfigObserve), "file", "/anything") {
		t.Error("/ covers every key")
	}
}

// blocking observes until its context ends.
type blocking struct{ ended chan error }

func (b blocking) Key() string                                  { return "/k" }
func (b blocking) Diff(providers.Observation) []configv1.Change { return nil }
func (b blocking) Observe(ctx context.Context) (providers.Observation, error) {
	<-ctx.Done()
	b.ended <- ctx.Err()
	return nil, ctx.Err()
}

func (b blocking) Apply(context.Context, providers.Observation) (bool, error) { return false, nil }

func TestConfigTaskStops(t *testing.T) {
	ended := make(chan error, 8)
	stop := make(chan struct{})
	h := newHost(t, func(s *Service) {
		s.stop = stop
		s.types = providers.Types{"block": func(json.RawMessage) (providers.Resource, error) { return blocking{ended}, nil }}
	})
	h.config("allow", "config.observe block /\n")
	item := configv1.TaskItem{ID: "a", Type: "block", Spec: json.RawMessage(`{}`)}
	second := item
	second.ID = "b"
	input := configInput(t, item, second)

	// The deadline of the task: both items are in the output.
	short := command(agentv1.TaskConfigObserve, input)
	short.TimeoutMillis = 1000
	got := results(t, h.send(seal(t, controllerKey, agentv1.KindCommand, short), agentv1.TaskConfigObserve))
	if got[0].Status != configv1.StatusFailed || got[0].Error.Class != configv1.ClassTimedOut ||
		got[1].Status != configv1.StatusNotRun || got[1].Error.Class != configv1.ClassTimedOut {
		t.Fatalf("timed out = %+v", got)
	}
	<-ended

	// A caller that goes away.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := h.client.Forward(ctx, seal(t, controllerKey, agentv1.KindCommand, command(agentv1.TaskConfigObserve, input)), agentv1.TaskConfigObserve, nil); err == nil {
		t.Fatal("expected no reply")
	}
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the work went on without a caller")
	}

	// A stop of the service.
	go func() {
		time.Sleep(200 * time.Millisecond)
		close(stop)
	}()
	got = results(t, h.task(agentv1.TaskConfigObserve, input))
	if got[0].Error.Class != configv1.ClassCancelled || got[1].Status != configv1.StatusNotRun {
		t.Fatalf("stopped = %+v", got)
	}
}

// slowApply delays the write, so that another apply can start meanwhile.
type slowApply struct {
	providers.Resource
	writing chan struct{}
}

func (s slowApply) Apply(ctx context.Context, observed providers.Observation) (bool, error) {
	select {
	case s.writing <- struct{}{}:
		time.Sleep(300 * time.Millisecond)
	default:
	}
	return s.Resource.Apply(ctx, observed)
}

func TestAppliesDoNotOverlap(t *testing.T) {
	writing := make(chan struct{}, 1)
	h, root := configHost(t, func(s *Service, _ string) {
		file := s.types[configv1.TypeFile]
		s.types = providers.Types{configv1.TypeFile: func(spec json.RawMessage) (providers.Resource, error) {
			resource, err := file(spec)
			return slowApply{resource, writing}, err
		}}
	})
	h.config("allow", "config.observe file /\nconfig.apply file /\n")
	target := filepath.Join(root, "f")
	first, second := fileItem(t, "a", target, "from-first"), fileItem(t, "a", target, "from-second")
	for _, item := range []*configv1.TaskItem{&first, &second} {
		item.Fingerprint = results(t, h.task(agentv1.TaskConfigObserve, configInput(t, *item)))[0].Fingerprint
	}
	envelope := seal(t, controllerKey, agentv1.KindCommand, command(agentv1.TaskConfigApply, configInput(t, first)))
	done := make(chan agentv1.ExecReply, 1)
	go func() {
		reply, _ := h.client.Forward(context.Background(), envelope, agentv1.TaskConfigApply, nil)
		done <- reply
	}()
	<-writing
	// A task that cannot get its turn in time writes nothing.
	short := command(agentv1.TaskConfigApply, configInput(t, second))
	short.TimeoutMillis = 100
	got := results(t, h.send(seal(t, controllerKey, agentv1.KindCommand, short), agentv1.TaskConfigApply))
	if got[0].Status != configv1.StatusNotRun || got[0].Error.Class != configv1.ClassTimedOut {
		t.Fatalf("no turn = %+v", got)
	}
	// One that waits sees the first one's write: its plan is stale.
	got = results(t, h.task(agentv1.TaskConfigApply, configInput(t, second)))
	if got[0].Error == nil || got[0].Error.Class != configv1.ClassStalePlan {
		t.Fatalf("second = %+v", got)
	}
	if applied := results(t, <-done); applied[0].Status != configv1.StatusChanged {
		t.Fatalf("first = %+v", applied)
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "from-first" {
		t.Fatalf("content = %q, %v", content, err)
	}
}

// A plan is judged by the groups an apply may give or take (ADR-0013 D8).
func TestGroupGrantsComeFromApplyLines(t *testing.T) {
	h := newHost(t)
	h.config("allow", "config.observe user app\nconfig.observe group web\nconfig.apply group sudo\n")
	allowed, scope, grants := h.service.taskAllowed(agentv1.TaskConfigObserve)
	if !allowed || !inScope(scope, configv1.TypeUser, "app") {
		t.Fatalf("scope = %+v", scope)
	}
	if !inScope(grants, configv1.TypeGroup, "sudo") || inScope(grants, configv1.TypeGroup, "web") {
		t.Fatalf("grants = %+v", grants)
	}
}
