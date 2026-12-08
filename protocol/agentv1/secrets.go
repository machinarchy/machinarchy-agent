package agentv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Secret values of a task (machinarchy ADR-079 §3). This package carries them
// as opaque bytes: their form is configv1.SecretValues, which also checks them
// against the signed task.

// MaxSecretValuesBytes bounds that message.
const MaxSecretValuesBytes = 128 << 10

// SecretsRequest asks for the values of one command the agent holds. It is
// signed by the agent key and sent over a live lease.
type SecretsRequest struct {
	ProtocolVersion int       `json:"protocol_version"`
	RequestID       string    `json:"request_id"`
	AgentID         string    `json:"agent_id"`
	LeaseID         string    `json:"lease_id"`
	CommandID       string    `json:"command_id"`
	SentAt          time.Time `json:"sent_at"`
}

// Validate checks the static shape.
func (r *SecretsRequest) Validate() error {
	if err := validVersion(r.ProtocolVersion); err != nil {
		return err
	}
	switch {
	case !ValidIdentifier(r.RequestID), !ValidIdentifier(r.AgentID), !ValidIdentifier(r.LeaseID), !ValidIdentifier(r.CommandID):
		return errors.New("secrets request identifiers are invalid")
	case r.SentAt.IsZero():
		return errors.New("sent_at is required")
	}
	return nil
}

// SignerAgentID identifies the agent whose key signs this request.
func (r *SecretsRequest) SignerAgentID() string { return r.AgentID }

// SecretsResponse is signed by the controller. A refused request is a gRPC
// status, not a response.
type SecretsResponse struct {
	ProtocolVersion int             `json:"protocol_version"`
	RequestID       string          `json:"request_id"`
	AgentID         string          `json:"agent_id"`
	CommandID       string          `json:"command_id"`
	Secrets         json.RawMessage `json:"secrets"`
}

// Validate checks the static shape.
func (r *SecretsResponse) Validate() error {
	if err := validVersion(r.ProtocolVersion); err != nil {
		return err
	}
	switch {
	case !ValidIdentifier(r.RequestID), !ValidIdentifier(r.AgentID), !ValidIdentifier(r.CommandID):
		return errors.New("secrets response identifiers are invalid")
	case len(r.Secrets) == 0, len(r.Secrets) > MaxSecretValuesBytes:
		return errors.New("secrets are missing or too large")
	}
	return nil
}

// AppendExecSecrets adds the line of secret values to the input SealExec made.
func AppendExecSecrets(input, secrets []byte) ([]byte, error) {
	if len(secrets) == 0 || len(secrets) > MaxSecretValuesBytes || bytes.IndexByte(secrets, '\n') >= 0 {
		return nil, fmt.Errorf("%w: secret values", ErrInvalidMessage)
	}
	out := append(append([]byte(nil), input...), secrets...)
	return append(out, '\n'), nil
}

// CutExecSecrets separates the executor's stdin into the request, which goes to
// SplitExecInput, and the line of secret values, nil when there is none.
func CutExecSecrets(input []byte) (request, secrets []byte) {
	key := bytes.IndexByte(input, '\n')
	if key < 0 {
		return input, nil
	}
	envelope := bytes.IndexByte(input[key+1:], '\n')
	if envelope < 0 {
		return input, nil
	}
	end := key + 1 + envelope + 1
	if end == len(input) {
		return input, nil
	}
	return input[:end], bytes.TrimSuffix(input[end:], []byte("\n"))
}
