package rootexec

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// openDescriptors counts this process's open files and sockets.
func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Skipf("cannot list descriptors: %v", err)
	}
	return len(entries)
}

// Configuration tasks, also ones that fail or lose their caller, leave no
// goroutine and no open file behind.
func TestConfigTasksDoNotLeak(t *testing.T) {
	// A collection would close a forgotten file and hide the leak.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	h, root := configHost(t)
	h.config("allow", "config.observe file /\nconfig.apply file /\n")
	target := filepath.Join(root, "f")
	round := func(n int) {
		item := fileItem(t, "a", target, "v"+strconv.Itoa(n))
		item.Fingerprint = results(t, h.task(agentv1.TaskConfigObserve, configInput(t, item)))[0].Fingerprint
		results(t, h.task(agentv1.TaskConfigApply, configInput(t, item)))
		missing := fileItem(t, "a", filepath.Join(root, "none", "f"), "x")
		results(t, h.task(agentv1.TaskConfigObserve, configInput(t, missing)))
		stale := fileItem(t, "a", target, "w"+strconv.Itoa(n))
		stale.Fingerprint = item.Fingerprint
		results(t, h.task(agentv1.TaskConfigApply, configInput(t, stale)))
		// A caller that gives up at once.
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel()
		_, _ = h.client.Forward(ctx, seal(t, controllerKey, agentv1.KindCommand,
			command(agentv1.TaskConfigApply, configInput(t, stale))), agentv1.TaskConfigApply, nil)
		for len(h.served) > 0 {
			<-h.served
		}
	}
	// settled waits for connections still being closed.
	settled := func(maxGoroutines, maxDescriptors int) (int, int) {
		deadline := time.Now().Add(10 * time.Second)
		for {
			goroutines, descriptors := runtime.NumGoroutine(), openDescriptors(t)
			if (goroutines <= maxGoroutines && descriptors <= maxDescriptors) || time.Now().After(deadline) {
				return goroutines, descriptors
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	for n := range 3 {
		round(n)
	}
	time.Sleep(500 * time.Millisecond) // let the warm-up connections close
	baseGoroutines, baseDescriptors := runtime.NumGoroutine(), openDescriptors(t)
	for n := range 40 {
		round(10 + n)
	}
	// A small margin for the runtime; a leak of one per round would be 40.
	goroutines, descriptors := settled(baseGoroutines+2, baseDescriptors+2)
	if goroutines > baseGoroutines+2 || descriptors > baseDescriptors+2 {
		t.Fatalf("goroutines %d -> %d, descriptors %d -> %d", baseGoroutines, goroutines, baseDescriptors, descriptors)
	}
}
