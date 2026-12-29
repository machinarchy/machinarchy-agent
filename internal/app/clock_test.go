package app

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// startLogged starts an agent that has joined before and returns its log.
func (e *env) startLogged(t *testing.T) *lockedBuffer {
	t.Helper()
	log := &lockedBuffer{}
	agent, err := New(e.config(nil), "test", slog.New(slog.NewTextHandler(log, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- agent.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return log
}

func waitForLog(t *testing.T, log *lockedBuffer, want string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		text := log.String()
		if strings.Contains(text, want) {
			return text
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q was not logged:\n%s", want, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A controller that tells its time lets the agent say how far its clock is off.
// Setting the clock right is then all it takes.
func TestWrongClockIsNamed(t *testing.T) {
	for _, test := range []struct {
		name  string
		ahead time.Duration // of the controller
		want  string
	}{
		{"slow host", 5 * time.Minute, "clock is 5m0s behind"},
		{"fast host", -time.Hour, "clock is 1h0m0s ahead of"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newEnv(t)
			r := e.start(e.config(nil))
			e.waitServing(t)
			if err := r.stop(t); err != nil {
				t.Fatal(err)
			}
			e.controller.ClockAhead.Store(int64(test.ahead))
			log := e.startLogged(t)
			// The times differ by a second or so: they are read apart.
			text := waitForLog(t, log, "controller's")
			near := test.ahead.Abs()
			found := false
			for d := near - 2*time.Second; d <= near+2*time.Second; d += time.Second {
				direction := " behind"
				if test.ahead < 0 {
					direction = " ahead of"
				}
				found = found || strings.Contains(text, "clock is "+d.String()+direction)
			}
			if !found || !strings.Contains(text, "timedatectl") {
				t.Fatalf("want about %q and how to fix it:\n%s", test.want, text)
			}
			e.controller.ClockAhead.Store(0)
			e.waitServing(t)
		})
	}
}

// A controller that does not tell its time is heard as before.
func TestWrongClockWithAnOlderController(t *testing.T) {
	e := newEnv(t)
	r := e.start(e.config(nil))
	e.waitServing(t)
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	e.controller.NoServerTime.Store(true)
	e.controller.ClockAhead.Store(int64(5 * time.Minute))
	log := e.startLogged(t)
	if text := waitForLog(t, log, "lease renewal failed"); !strings.Contains(text, "not authorized") || strings.Contains(text, "clock") {
		t.Fatalf("log:\n%s", text)
	}
}
