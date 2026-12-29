package app

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

// An agent must be back within half a minute of the end of an outage, however
// long it lasted, and the agents must not all come at the same moment.
func TestRetryWaitsStayShortAndRandom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var at []time.Time
		_, err := retry(context.Background(), slog.New(slog.DiscardHandler), "call", func() (struct{}, error) {
			at = append(at, time.Now())
			if len(at) < 40 {
				return struct{}{}, errors.New("controller is down")
			}
			return struct{}{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		checkWaits(t, at, 15*time.Second)
	})
}

func TestStreamReopenWaitsStayShortAndRandom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var at []time.Time
		// Without an identity every stream attempt fails at once.
		a := &Agent{logger: slog.New(recordTimes{Handler: slog.DiscardHandler, record: func(now time.Time) {
			if at = append(at, now); len(at) == 40 {
				cancel()
			}
		}})}
		if err := a.consume(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		checkWaits(t, at, 10*time.Second)
	})
}

// checkWaits checks the waits between attempts: none is longer than ceiling,
// and the settled ones are spread over the upper half of it.
func checkWaits(t *testing.T, at []time.Time, ceiling time.Duration) {
	t.Helper()
	settled := map[time.Duration]bool{}
	for i := 1; i < len(at); i++ {
		wait := at[i].Sub(at[i-1])
		if wait > ceiling {
			t.Fatalf("wait %d is %s, longer than %s", i, wait, ceiling)
		}
		if i > 10 {
			if wait < ceiling/2 {
				t.Fatalf("settled wait %d is %s, shorter than %s", i, wait, ceiling/2)
			}
			settled[wait] = true
		}
	}
	if len(settled) < 2 {
		t.Fatalf("settled waits are not random: %v", settled)
	}
}

type recordTimes struct {
	slog.Handler
	record func(time.Time)
}

func (recordTimes) Enabled(context.Context, slog.Level) bool { return true }

func (r recordTimes) Handle(context.Context, slog.Record) error {
	r.record(time.Now())
	return nil
}
