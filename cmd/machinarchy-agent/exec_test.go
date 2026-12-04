package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/machinarchy/machinarchy-agent/internal/ephemeral"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func TestExecUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"--host-id", "h"}, {"--stdio", "--host-id", "h", "extra"}, {"--unknown"}} {
		var out, errOut bytes.Buffer
		if code := runExec(args, strings.NewReader(""), &out, &errOut); code != ephemeral.ExitUsage || out.Len() != 0 {
			t.Errorf("runExec(%v) = %d, %q", args, code, out.String())
		}
	}
}

// exec needs no configuration; a bad request is answered on stdout.
func TestExecRefusesOnStdout(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no host id":  {[]string{"--stdio"}, ephemeral.ExitUsage},
		"bad root":    {[]string{"--stdio", "--host-id", "h", "--state-root", "../x"}, ephemeral.ExitUsage},
		"bad request": {[]string{"--stdio", "--host-id", "h"}, ephemeral.ExitReplied},
	} {
		var out, errOut bytes.Buffer
		if code := runExec(tc.args, strings.NewReader("junk"), &out, &errOut); code != tc.code {
			t.Errorf("%s: runExec() = %d", name, code)
		}
		reply, err := agentv1.ParseExecReply(out.Bytes())
		if err != nil || reply.Refusal == nil {
			t.Errorf("%s: reply %q, %v", name, out.String(), err)
		}
	}
}
