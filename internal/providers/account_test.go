package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// fakeAccounts is a host's account files and tools. The tools record their argv
// and append what the next observation needs.
type fakeAccounts struct {
	t       *testing.T
	dir     string
	ran     []string
	remote  map[string]bool // names another account source holds
	busy    bool
	code    int
	granted []string
	during  func(context.Context)
}

const (
	fakePasswd = "root:x:0:0:root:/root:/bin/bash\n" +
		"toor:x:0:0::/root:/bin/bash\n" +
		"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n" +
		"nobody:x:65534:65534:nobody:/:/usr/sbin/nologin\n" +
		"machagent:x:998:998::/var/lib/machinarchy-agent:/usr/sbin/nologin\n" +
		"deploy:x:1000:1000::/home/deploy:/bin/bash\n" +
		"app:x:1001:1001:App:/srv/app:/bin/sh\n"
	fakeGroups = "root:x:0:\n" +
		"daemon:x:1:\n" +
		"shadow:x:42:\n" +
		"alias:x:42:\n" +
		"sudo:x:27:\n" +
		"adm:x:4:app\n" +
		"machagent:x:998:\n" +
		"machinarchy-exec:x:997:deploy,ghost\n" +
		"deploy:x:1000:\n" +
		"app:x:1001:\n" +
		"web:x:1002:\n" +
		"empty:x:1003:\n"
)

func newAccounts(t *testing.T) *fakeAccounts {
	t.Helper()
	f := &fakeAccounts{t: t, dir: t.TempDir(), remote: map[string]bool{}, granted: []string{"adm", "web", "app", "sudo", "empty"}}
	for name, content := range map[string]string{"passwd": fakePasswd, "group": fakeGroups, "shells": "# shells\n/bin/sh\n/bin/bash\n"} {
		f.set(name, content)
	}
	return f
}

func (f *fakeAccounts) set(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeAccounts) run(ctx context.Context, path string, args ...string) (programResult, error) {
	if path == getent {
		if f.remote[args[len(args)-1]] {
			return programResult{}, nil
		}
		return programResult{code: getentNotFound}, nil
	}
	f.ran = append(f.ran, path+" "+strings.Join(args, " "))
	if f.during != nil {
		f.during(ctx)
	}
	return programResult{code: f.code}, nil
}

func (f *fakeAccounts) item(ctx context.Context, itemType string, apply bool, spec, fingerprint string) configv1.ItemResult {
	options := AccountOptions{Dir: f.dir, Run: f.run, Running: func(int64) (bool, error) { return f.busy, nil }}
	types := Types{configv1.TypeUser: UserType(options), configv1.TypeGroup: GroupType(options)}
	return Run(ctx, types, Request{
		Apply: apply, Allowed: func(string, string) bool { return true },
		Grantable: func(group string) bool { return slices.Contains(f.granted, group) },
		Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
			{ID: "a", Type: itemType, Spec: json.RawMessage(spec), Fingerprint: fingerprint},
		}},
	}).Items[0]
}

// apply plans and applies, and returns the programs that ran.
func (f *fakeAccounts) apply(t *testing.T, itemType, spec string) []string {
	t.Helper()
	plan := f.item(context.Background(), itemType, false, spec, "")
	if plan.Status != configv1.StatusDrifted {
		t.Fatalf("plan = %+v %+v", plan, plan.Error)
	}
	if len(f.ran) != 0 {
		t.Fatalf("observe ran %v", f.ran)
	}
	// The fake tools change nothing, so a successful run fails verification.
	result := f.item(context.Background(), itemType, true, spec, plan.Fingerprint)
	if result.Error == nil || result.Error.Class != configv1.ClassVerificationFailed || !result.HostMayHaveChanged {
		t.Fatalf("apply = %+v %+v", result, result.Error)
	}
	return f.ran
}

func TestAccountArgv(t *testing.T) {
	for name, tc := range map[string]struct{ itemType, spec, want string }{
		"create": {configv1.TypeUser, `{"name":"new"}`, useradd + " -M -U -- new"},
		"create all": {configv1.TypeUser,
			`{"name":"new","uid":2000,"system":true,"group":"web","groups":["adm","sudo"],"home":"/srv/new","shell":"/usr/sbin/nologin","comment":"New one"}`,
			useradd + " -M -u 2000 -r -g web -G adm,sudo -d /srv/new -s /usr/sbin/nologin -c New one -- new"},
		"modify":        {configv1.TypeUser, `{"name":"app","groups":["web"],"shell":"/bin/bash","comment":"x"}`, usermod + " -G web -s /bin/bash -c x -- app"},
		"no groups":     {configv1.TypeUser, `{"name":"app","groups":[]}`, usermod + " -G  -- app"},
		"primary":       {configv1.TypeUser, `{"name":"app","group":"web"}`, usermod + " -g web -- app"},
		"remove":        {configv1.TypeUser, `{"name":"app","state":"absent"}`, userdel + " -- app"},
		"group":         {configv1.TypeGroup, `{"name":"new"}`, groupadd + " -- new"},
		"group all":     {configv1.TypeGroup, `{"name":"new","gid":2000,"system":true}`, groupadd + " -g 2000 -r -- new"},
		"group removal": {configv1.TypeGroup, `{"name":"empty","state":"absent"}`, groupdel + " -- empty"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := newAccounts(t).apply(t, tc.itemType, tc.spec); !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("ran %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccountRefusals(t *testing.T) {
	const (
		denied = configv1.ClassNotAllowed
		cannot = configv1.ClassPreconditionFailed
	)
	user, group := configv1.TypeUser, configv1.TypeGroup
	for name, tc := range map[string]struct {
		itemType, spec string
		class          configv1.ErrorClass
		host           func(*fakeAccounts)
	}{
		"root":                    {user, `{"name":"root","shell":"/bin/sh"}`, denied, nil},
		"second uid 0":            {user, `{"name":"toor","comment":"x"}`, denied, nil},
		"nobody":                  {user, `{"name":"nobody","state":"absent"}`, denied, nil},
		"agent":                   {user, `{"name":"machagent","shell":"/bin/sh"}`, denied, nil},
		"controller login":        {user, `{"name":"deploy","comment":"x"}`, denied, nil},
		"controller removal":      {user, `{"name":"deploy","state":"absent"}`, denied, nil},
		"listed before it exists": {user, `{"name":"ghost"}`, denied, nil},
		"system user removal":     {user, `{"name":"daemon","state":"absent"}`, denied, nil},
		"give controller group":   {user, `{"name":"app","groups":["adm","machinarchy-exec"]}`, denied, nil},
		"give shadow":             {user, `{"name":"new","groups":["shadow"]}`, denied, nil},
		"give shadow by alias":    {user, `{"name":"new","groups":["alias"]}`, denied, nil},
		"primary root":            {user, `{"name":"new","group":"root"}`, denied, nil},
		"group not granted":       {user, `{"name":"app","groups":["adm","sudo"]}`, denied, func(f *fakeAccounts) { f.granted = []string{"adm"} }},
		"take not granted":        {user, `{"name":"app","groups":[]}`, denied, func(f *fakeAccounts) { f.granted = nil }},
		"removal takes":           {user, `{"name":"app","state":"absent"}`, denied, func(f *fakeAccounts) { f.granted = nil }},
		"missing group":           {user, `{"name":"app","groups":["nothere"]}`, cannot, nil},
		"other uid":               {user, `{"name":"app","uid":2000}`, cannot, nil},
		"other home":              {user, `{"name":"app","home":"/home/app"}`, cannot, nil},
		"unlisted shell":          {user, `{"name":"app","shell":"/tmp/sh"}`, cannot, nil},
		"private group exists":    {user, `{"name":"web"}`, cannot, nil},
		"remote user":             {user, `{"name":"ldap"}`, cannot, func(f *fakeAccounts) { f.remote["ldap"] = true }},
		"running processes":       {user, `{"name":"app","state":"absent"}`, cannot, func(f *fakeAccounts) { f.busy = true }},
		"unreadable line":         {user, `{"name":"app"}`, configv1.ClassIOError, func(f *fakeAccounts) { f.set("passwd", "app:x\n") }},
		"root group":              {group, `{"name":"root","state":"absent"}`, denied, nil},
		"new protected group":     {group, `{"name":"disk"}`, denied, nil},
		"alias of shadow":         {group, `{"name":"alias","state":"absent"}`, denied, nil},
		"system group removal":    {group, `{"name":"sudo","state":"absent"}`, denied, nil},
		"group with members":      {group, `{"name":"web","state":"absent"}`, cannot, func(f *fakeAccounts) { f.set("group", "web:x:1002:app\n") }},
		"primary of a user":       {group, `{"name":"app","state":"absent"}`, cannot, nil},
		"other gid":               {group, `{"name":"web","gid":2000}`, cannot, nil},
		"remote group":            {group, `{"name":"ldap"}`, cannot, func(f *fakeAccounts) { f.remote["ldap"] = true }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccounts(t)
			if tc.host != nil {
				tc.host(f)
			}
			for _, apply := range []bool{false, true} {
				result := f.item(context.Background(), tc.itemType, apply, tc.spec, "")
				if result.Status != configv1.StatusFailed || result.Error == nil || result.Error.Class != tc.class || result.HostMayHaveChanged {
					t.Fatalf("apply=%v: %+v %+v, want %s", apply, result, result.Error, tc.class)
				}
			}
			if len(f.ran) != 0 {
				t.Fatalf("ran %v", f.ran)
			}
		})
	}
}

// What already matches is compliant, also for a protected account.
func TestAccountCompliant(t *testing.T) {
	f := newAccounts(t)
	for spec, itemType := range map[string]string{
		`{"name":"root","shell":"/bin/bash"}`:                      configv1.TypeUser,
		`{"name":"app","uid":1001,"group":"app","groups":["adm"]}`: configv1.TypeUser,
		`{"name":"gone","state":"absent"}`:                         configv1.TypeUser,
		`{"name":"root"}`:                                          configv1.TypeGroup,
		`{"name":"nothere","state":"absent"}`:                      configv1.TypeGroup,
	} {
		if got := f.item(context.Background(), itemType, false, spec, ""); got.Status != configv1.StatusCompliant {
			t.Errorf("%s: %+v %+v", spec, got, got.Error)
		}
	}
}

func TestAccountApplyFailures(t *testing.T) {
	const spec = `{"name":"app","comment":"x"}`
	f := newAccounts(t)
	plan := f.item(context.Background(), configv1.TypeUser, false, spec, "")

	// The account changed since the plan.
	f.set("passwd", strings.Replace(fakePasswd, ":App:", ":Other:", 1))
	if got := f.item(context.Background(), configv1.TypeUser, true, spec, plan.Fingerprint); got.Error == nil || got.Error.Class != configv1.ClassStalePlan {
		t.Fatalf("stale: %+v %+v", got, got.Error)
	}

	// A refusing tool.
	f.set("passwd", fakePasswd)
	f.code = 8
	if got := f.item(context.Background(), configv1.TypeUser, true, spec, plan.Fingerprint); got.Error == nil || got.Error.Class != configv1.ClassPreconditionFailed || !got.HostMayHaveChanged {
		t.Fatalf("refused: %+v %+v", got, got.Error)
	}

	// A cancelled task changes nothing.
	f.code, f.ran = 0, nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := f.item(ctx, configv1.TypeUser, true, spec, plan.Fingerprint); got.Status != configv1.StatusNotRun || len(f.ran) != 0 {
		t.Fatalf("cancelled: %+v %v", got, f.ran)
	}

	// A started tool is not stopped by a cancel.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	f.during = func(running context.Context) {
		cancel()
		if running.Err() != nil {
			t.Error("the change was given a context that ends")
		}
	}
	f.item(ctx, configv1.TypeUser, true, spec, plan.Fingerprint)
}
