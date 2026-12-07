package agentv1

import (
	"encoding/json"
	"strings"
	"testing"
)

func samplePrivilegedCommand() *Command {
	command := sampleCommand()
	command.CommandID, command.Capability, command.Input = "cmd-2", TaskExecutorProbe, json.RawMessage(`{}`)
	command.Privileged, command.HostID = true, "host-1"
	return command
}

func samplePrivilegedExecRequest() *ExecRequest {
	request := sampleExecRequest()
	request.Privileged = true
	return request
}

func TestPrivilegedCommandNamesAHost(t *testing.T) {
	if err := samplePrivilegedCommand().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Command){
		"no host":                func(c *Command) { c.HostID = "" },
		"bad host":               func(c *Command) { c.HostID = "a.b" },
		"host without privilege": func(c *Command) { c.Privileged = false },
		"cancel with privilege": func(c *Command) {
			c.Type, c.Capability, c.Input, c.TimeoutMillis = CommandOperationCancel, "", nil, 0
		},
	} {
		command := samplePrivilegedCommand()
		change(command)
		if command.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An older receiver must refuse a privileged request, never run it
// unprivileged: strict decoding rejects the new fields.
func TestOlderReceiversRefusePrivilegedRequests(t *testing.T) {
	raw, err := Seal(testKey(1), KindCommand, samplePrivilegedCommand())
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := DecodeStrict(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	var older struct {
		ProtocolVersion int             `json:"protocol_version"`
		CommandID       string          `json:"command_id"`
		AgentID         string          `json:"agent_id"`
		Type            CommandType     `json:"type"`
		IssuedAt        string          `json:"issued_at"`
		ExpiresAt       string          `json:"expires_at"`
		OperationID     string          `json:"operation_id"`
		Capability      string          `json:"capability"`
		Input           json.RawMessage `json:"input"`
		TimeoutMillis   int64           `json:"timeout_ms"`
	}
	if err := DecodeStrict(envelope.Body, &older); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("an older decoder accepted a privileged command: %v", err)
	}
}

func TestExecutorUpgradeInput(t *testing.T) {
	good := ExecutorUpgradeInput{SHA256: strings.Repeat("a1", 32), Size: 10}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]ExecutorUpgradeInput{
		"short":      {SHA256: "ab", Size: 10},
		"upper case": {SHA256: strings.Repeat("A1", 32), Size: 10},
		"not hex":    {SHA256: strings.Repeat("zz", 32), Size: 10},
		"empty":      {SHA256: good.SHA256},
		"too large":  {SHA256: good.SHA256, Size: MaxExecutorBytes + 1},
	} {
		if input.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
