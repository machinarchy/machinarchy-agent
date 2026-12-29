package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestEachTaskHasOneLogLine(t *testing.T) {
	registry := capabilities.NewStatic(map[string]capabilities.Capability{
		"test.echo": echo,
		"test.fail": capabilities.Func(func(context.Context, json.RawMessage) (json.RawMessage, error) {
			return nil, errors.New("boom")
		}),
	})
	logs := &logBuffer{}
	h := newHarness(t, registry, nil)
	h.stop()
	h.logger = slog.New(slog.NewJSONHandler(logs, nil))
	h.start()

	commands := []agentv1.Command{
		request("operation-ok", "test.echo", `{"value":"do-not-log"}`),
		request("operation-failed", "test.fail", `{"value":"do-not-log"}`),
		request("operation-refused", "test.unknown", `{"value":"do-not-log"}`),
	}
	for _, cmd := range commands {
		h.handle(cmd)
	}
	h.pub.waitFor(t, "operation-ok", agentv1.StatusSucceeded)
	h.pub.waitFor(t, "operation-failed", agentv1.StatusFailed)
	h.pub.waitFor(t, "operation-refused", agentv1.StatusRejected)
	h.handle(commands[0]) // redelivered
	h.stop()

	lines := map[string][]map[string]any{}
	for line := range strings.Lines(logs.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] != "operation finished" {
			continue
		}
		if strings.Contains(line, "do-not-log") {
			t.Errorf("line carries input or output: %s", line)
		}
		id, _ := entry["operation_id"].(string)
		lines[id] = append(lines[id], entry)
	}
	for id, want := range map[string]struct {
		capability, status string
		ran                bool
	}{
		"operation-ok":      {"test.echo", "succeeded", true},
		"operation-failed":  {"test.fail", "failed", true},
		"operation-refused": {"test.unknown", "rejected", false},
	} {
		if len(lines[id]) != 1 {
			t.Errorf("%s: %d lines, want 1", id, len(lines[id]))
			continue
		}
		entry := lines[id][0]
		if entry["capability"] != want.capability || entry["status"] != want.status {
			t.Errorf("%s: %v", id, entry)
		}
		if _, ran := entry["duration"]; ran != want.ran {
			t.Errorf("%s: duration present = %t, want %t", id, ran, want.ran)
		}
	}
}
