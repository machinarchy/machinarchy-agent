package agentv1

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func sampleExecRequest() *ExecRequest {
	return &ExecRequest{
		ProtocolVersion: ProtocolVersion, CommandID: "cmd-1", HostID: "host-1", OperationID: "op-1", TargetID: "target-1",
		Attempt: 1, Action: ExecActionLaunch, IssuedAt: fixedTime, ExpiresAt: fixedTime.Add(5 * time.Minute),
		Launch: &ExecLaunch{Task: TaskExecRun, Input: json.RawMessage(`{"argv":["uname","-a"]}`), TimeoutSeconds: 60},
	}
}

func sampleExecReply() *ExecReply {
	code := 0
	return &ExecReply{ProtocolVersion: ProtocolVersion, ExecutorVersion: "v1.0.0", CommandID: "cmd-1",
		State: ExecStateExited, ExitCode: &code, Stdout: &ExecStream{Size: 3, Data: []byte("ok\n")}, Stderr: &ExecStream{}}
}

func TestExecInputRoundTrip(t *testing.T) {
	key := testKey(1)
	input, err := SealExec(key, sampleExecRequest())
	if err != nil {
		t.Fatal(err)
	}
	public, envelope, err := SplitExecInput(input)
	if err != nil || !public.Equal(key.Public()) {
		t.Fatalf("SplitExecInput() = %v", err)
	}
	var got ExecRequest
	if err := Open(public, KindExecRequest, envelope, MaxCommandMessageBytes, &got); err != nil || got.CommandID != "cmd-1" {
		t.Fatalf("Open() = %v, %+v", err, got)
	}
	// The kinds do not cross, in either direction.
	var command Command
	if err := Open(public, KindCommand, envelope, MaxCommandMessageBytes, &command); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("an exec request opened as a command: %v", err)
	}
	sealed, err := Seal(key, KindCommand, sampleCommand())
	if err != nil {
		t.Fatal(err)
	}
	if err := Open(public, KindExecRequest, sealed, MaxCommandMessageBytes, &got); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("a command opened as an exec request: %v", err)
	}
	relabelled := bytes.Replace(sealed, []byte(`"kind":"command"`), []byte(`"kind":"exec.request"`), 1)
	if err := Open(public, KindExecRequest, relabelled, MaxCommandMessageBytes, &got); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("a relabelled command was accepted: %v", err)
	}
}

func TestSplitExecInputRejects(t *testing.T) {
	line := EncodePublicKey(testKey(1).Public().(ed25519.PublicKey))
	for name, input := range map[string]string{
		"empty":     "",
		"no line":   line,
		"no body":   line + "\n",
		"bad key":   "nope\n{}",
		"oversized": line + "\n" + strings.Repeat(" ", MaxCommandMessageBytes),
	} {
		if _, _, err := SplitExecInput([]byte(input)); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("%s: SplitExecInput() = %v", name, err)
		}
	}
}

func TestExecRequestValidation(t *testing.T) {
	mutate := func(change func(*ExecRequest)) *ExecRequest { r := sampleExecRequest(); change(r); return r }
	invalid := map[string]*ExecRequest{
		"version":              mutate(func(r *ExecRequest) { r.ProtocolVersion = 2 }),
		"command id traversal": mutate(func(r *ExecRequest) { r.CommandID = "../x" }),
		"host id":              mutate(func(r *ExecRequest) { r.HostID = "" }),
		"operation traversal":  mutate(func(r *ExecRequest) { r.OperationID = ".." }),
		"target traversal":     mutate(func(r *ExecRequest) { r.TargetID = "a/b" }),
		"attempt":              mutate(func(r *ExecRequest) { r.Attempt = 0 }),
		"lifetime":             mutate(func(r *ExecRequest) { r.ExpiresAt = r.IssuedAt.Add(MaxCommandLifetime + time.Second) }),
		"window":               mutate(func(r *ExecRequest) { r.ExpiresAt = r.IssuedAt }),
		"action":               mutate(func(r *ExecRequest) { r.Action = "run" }),
		"launch without body":  mutate(func(r *ExecRequest) { r.Launch = nil }),
		"cancel with launch":   mutate(func(r *ExecRequest) { r.Action = ExecActionCancel }),
		"negative offset": mutate(func(r *ExecRequest) {
			r.Action, r.Launch, r.Status = ExecActionStatus, nil, &ExecStatusQuery{StdoutFrom: -1}
		}),
		"no input":                mutate(func(r *ExecRequest) { r.Launch.Input = nil }),
		"no timeout":              mutate(func(r *ExecRequest) { r.Launch.TimeoutSeconds = 0 }),
		"attached over an hour":   mutate(func(r *ExecRequest) { r.Launch.TimeoutSeconds = 3601 }),
		"detached over a day":     mutate(func(r *ExecRequest) { r.Launch.Detach, r.Launch.TimeoutSeconds = true, 86401 }),
		"attached with retention": mutate(func(r *ExecRequest) { r.Launch.RetentionDays = 1 }),
		"cap too small":           mutate(func(r *ExecRequest) { r.Launch.Detach, r.Launch.MaxOutputFileBytes = true, 1<<20-1 }),
		"retention too long":      mutate(func(r *ExecRequest) { r.Launch.Detach, r.Launch.RetentionDays = true, 366 }),
	}
	for name, request := range invalid {
		if err := request.Validate(); err == nil {
			t.Errorf("%s: Validate() succeeded", name)
		}
	}
	day := mutate(func(r *ExecRequest) {
		r.Launch.Detach, r.Launch.TimeoutSeconds, r.Launch.MaxOutputFileBytes, r.Launch.RetentionDays = true, 86400, MaxExecOutputFileBytes, 365
	})
	if err := day.Validate(); err != nil {
		t.Fatalf("a detached day-long run was rejected: %v", err)
	}
	request := sampleExecRequest()
	for want, at := range map[error]func() error{
		nil:                   func() error { return request.ValidateAt("host-1", fixedTime) },
		ErrExecWrongHost:      func() error { return request.ValidateAt("host-2", fixedTime) },
		ErrExecExpired:        func() error { return request.ValidateAt("host-1", request.ExpiresAt) },
		ErrExecIssuedInFuture: func() error { return request.ValidateAt("host-1", fixedTime.Add(-MaxClockSkew-time.Second)) },
	} {
		if got := at(); !errors.Is(got, want) {
			t.Errorf("ValidateAt() = %v, want %v", got, want)
		}
	}
}

func TestExecRunInput(t *testing.T) {
	for _, argv := range [][]string{nil, {""}, {"a", "b\x00"}, make([]string, MaxExecArgs+1)} {
		if (&ExecRunInput{Argv: argv}).Validate() == nil {
			t.Errorf("argv %q accepted", argv)
		}
	}
	if err := (&ExecRunInput{Argv: []string{"sh", "-c", "echo a\necho b", ""}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestUnsupportedVersionIsDistinct(t *testing.T) {
	key := testKey(1)
	raw, err := Seal(key, KindCommand, sampleCommand())
	if err != nil {
		t.Fatal(err)
	}
	var command Command
	newer := bytes.Replace(raw, []byte(`"v":1`), []byte(`"v":2`), 1)
	if err := Open(key.Public().(ed25519.PublicKey), KindCommand, newer, MaxCommandMessageBytes, &command); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("envelope version: %v", err)
	}
	request := sampleExecRequest()
	request.ProtocolVersion = 2
	if err := request.Validate(); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("body version: %v", err)
	}
}

func TestExecReplyFraming(t *testing.T) {
	framed, err := EncodeExecReply(sampleExecReply())
	if err != nil {
		t.Fatal(err)
	}
	noisy := append([]byte("Welcome to host\nno newline"), framed...)
	noisy = append([]byte("\n\n"), noisy...)
	reply, err := ParseExecReply(append(noisy, []byte("logout\r\n")...))
	if err != nil || reply.CommandID != "cmd-1" || string(reply.Stdout.Data) != "ok\n" {
		t.Fatalf("ParseExecReply() = %+v, %v", reply, err)
	}
	for name, output := range map[string]string{
		"empty":         "",
		"noise only":    "hello\n",
		"cut off":       string(framed[:len(framed)-5]),
		"unknown field": ExecReplyPrefix + `{"protocol_version":1,"executor_version":"v","ack":"done","x":1}`,
		"no result":     ExecReplyPrefix + `{"protocol_version":1,"executor_version":"v"}`,
		"exited no code": ExecReplyPrefix +
			`{"protocol_version":1,"executor_version":"v","state":"exited"}`,
		"refusal with state": ExecReplyPrefix +
			`{"protocol_version":1,"executor_version":"v","refusal":{"code":"busy"},"state":"running"}`,
		"bad stream": ExecReplyPrefix +
			`{"protocol_version":1,"executor_version":"v","state":"running","stdout":{"size":1,"from":2}}`,
	} {
		if _, err := ParseExecReply([]byte(output)); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("%s: ParseExecReply() = %v", name, err)
		}
	}
}

// The largest attached reply must fit the reply bound.
func TestExecReplyBoundHoldsLargestOutput(t *testing.T) {
	code := 255
	stream := &ExecStream{Size: 1 << 40, Data: bytes.Repeat([]byte{0xff}, ExecHeadBytes),
		Tail: bytes.Repeat([]byte{0xff}, MaxExecAttachedStreamBytes-ExecHeadBytes), Dropped: 1<<40 - MaxExecAttachedStreamBytes}
	reply := &ExecReply{ProtocolVersion: ProtocolVersion, ExecutorVersion: strings.Repeat("v", 64),
		CommandID: strings.Repeat("c", MaxIdentifierLength), State: ExecStateExited, ExitCode: &code,
		TimedOut: true, Cancelled: true, Stdout: stream, Stderr: stream}
	if _, err := EncodeExecReply(reply); err != nil {
		t.Fatal(err)
	}
}
