package rootexec

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/providers"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// keepAliveStep is how often a caller that went away is noticed.
const keepAliveStep = 2 * time.Second

const lockRetry = 20 * time.Millisecond

// scopeEntry is one "TASK TYPE PREFIX" line of the allow list.
type scopeEntry struct{ itemType, prefix string }

// scopeOf returns the well-formed entries of task. The prefix is the rest of
// the line: for package, service, user and group items one exact name
// (ADR-0011 D6, ADR-0012 D6, ADR-0013 D8), otherwise a path, absolute and clean, optionally ending in "/".
func scopeOf(lines []string, task string) []scopeEntry {
	var entries []scopeEntry
	for _, line := range lines {
		fields := strings.SplitN(line, " ", 3)
		if len(fields) != 3 || fields[0] != task || fields[1] == "" {
			continue
		}
		prefix := fields[2]
		if !validScope(fields[1], prefix) {
			continue
		}
		entries = append(entries, scopeEntry{itemType: fields[1], prefix: prefix})
	}
	return entries
}

func validScope(itemType, prefix string) bool {
	if itemType == configv1.TypePackage {
		return configv1.ValidPackageName(prefix)
	}
	if itemType == configv1.TypeService {
		return configv1.ValidServiceName(prefix)
	}
	if itemType == configv1.TypeUser || itemType == configv1.TypeGroup {
		return configv1.ValidAccountName(prefix)
	}
	clean := path.Clean(prefix)
	return path.IsAbs(prefix) && (prefix == clean || prefix == clean+"/")
}

// inScope: a prefix ending in "/" covers every key below it, any other prefix
// that key only.
func inScope(entries []scopeEntry, itemType, key string) bool {
	for _, entry := range entries {
		if entry.itemType != itemType {
			continue
		}
		if key == entry.prefix || (strings.HasSuffix(entry.prefix, "/") && strings.HasPrefix(key, entry.prefix)) {
			return true
		}
	}
	return false
}

// configure runs a configuration task. The task succeeds when it ran: failed
// and stopped items are in its output. A stop of the service, or a caller that
// went away, stops the work.
func (s *Service) configure(conn *net.UnixConn, task request, input configv1.TaskInput, secrets map[configv1.SecretRef][]byte, scope, grants []scopeEntry, reply *agentv1.ExecReply) {
	ctx, cancel := context.WithTimeout(context.Background(), task.timeout)
	defer cancel()
	every := s.keepAlive
	if every <= 0 {
		every = keepAliveStep
	}
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-s.stop:
				cancel()
				return
			case <-ticker.C:
				// An empty line is ignored by the caller; a failed write means
				// there is no caller.
				if conn.SetWriteDeadline(time.Now().Add(writeTimeout)) != nil {
					cancel()
					return
				}
				if _, err := conn.Write([]byte("\n")); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	// One apply at a time on this host, so that no other apply can write
	// between an item's observation and its write. A task that cannot get its
	// turn in time reports its items as not run.
	if task.task == agentv1.TaskConfigApply {
		release, err := lockApply(ctx, s.stateDir)
		switch {
		case err == nil:
			defer release()
		case ctx.Err() == nil:
			close(done)
			<-stopped
			finish(reply, nil, err, task.task+" failed")
			return
		}
	}
	output := providers.Run(ctx, s.types, providers.Request{
		Apply: task.task == agentv1.TaskConfigApply, Input: input, Secrets: secrets, Unpinned: task.catalog,
		Allowed: func(itemType, key string) bool { return inScope(scope, itemType, key) },
		// A plan is judged by what an apply may do.
		Grantable: func(group string) bool { return inScope(grants, configv1.TypeGroup, group) },
	})
	close(done)
	<-stopped
	encoded, err := json.Marshal(output)
	finish(reply, encoded, err, task.task+" failed")
}

// lockApply waits, until ctx ends, for the host's apply lock.
func lockApply(ctx context.Context, stateDir string) (func(), error) {
	lock, err := os.OpenFile(filepath.Join(stateDir, "apply.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // G304: fixed state path
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // G115: a file descriptor fits an int
		if err == nil {
			return func() { _ = lock.Close() }, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			select {
			case <-time.After(lockRetry):
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		_ = lock.Close()
		return nil, err
	}
}
