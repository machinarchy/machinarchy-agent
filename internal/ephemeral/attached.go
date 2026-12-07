package ephemeral

import (
	"os"
	"os/user"
	"sync"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// capture keeps the head and the tail of one stream within
// MaxExecAttachedStreamBytes.
type capture struct {
	head, ring []byte
	next       int // oldest byte of a full ring
	size       int64
}

const tailBytes = agentv1.MaxExecAttachedStreamBytes - agentv1.ExecHeadBytes

// Write implements io.Writer and never fails.
func (c *capture) Write(data []byte) (int, error) {
	written := len(data)
	c.size += int64(written)
	if room := agentv1.ExecHeadBytes - len(c.head); room > 0 {
		take := min(room, len(data))
		c.head, data = append(c.head, data[:take]...), data[take:]
	}
	if len(data) >= tailBytes {
		c.ring, c.next = append(c.ring[:0], data[len(data)-tailBytes:]...), 0
		return written, nil
	}
	if room := tailBytes - len(c.ring); room > 0 {
		take := min(room, len(data))
		c.ring, data = append(c.ring, data[:take]...), data[take:]
	}
	for len(data) > 0 {
		copied := copy(c.ring[c.next:], data)
		c.next, data = (c.next+copied)%tailBytes, data[copied:]
	}
	return written, nil
}

func (c *capture) stream() *agentv1.ExecStream {
	tail := append(append([]byte(nil), c.ring[c.next:]...), c.ring[:c.next]...)
	stream := &agentv1.ExecStream{Size: c.size, Data: c.head}
	if dropped := c.size - int64(len(c.head)+len(tail)); dropped > 0 {
		stream.Tail, stream.Dropped = tail, dropped
	} else {
		stream.Data = append(append([]byte(nil), c.head...), tail...)
	}
	return stream
}

// homeDir is where programs start.
func homeDir() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	if current, err := user.Current(); err == nil {
		return current.HomeDir
	}
	return "/"
}

// runAttached runs the program while the session stays open and replies once.
func (e *executor) runAttached(dir *stateDir, request *agentv1.ExecRequest, argv []string) *agentv1.ExecReply {
	reply := e.reply(request.CommandID)
	run := e.attached(reply, program{
		argv: argv, env: os.Environ(), dir: homeDir(),
		timeout: time.Duration(request.Launch.TimeoutSeconds) * time.Second,
	})
	dir.logTask(e.now(), request.Launch.Task, request.OperationID, outcome(run.exitCode, run.timedOut, run.cancelled))
	return reply
}

// attached runs p while the session stays open and puts its end in reply.
func (e *executor) attached(reply *agentv1.ExecReply, p program) result {
	stop, done := e.watchSession()
	stdout, stderr := &capture{}, &capture{}
	p.stdout, p.stderr, p.stop, p.killGrace = stdout, stderr, stop, e.killGrace
	run := runProgram(p)
	done()
	reply.State, reply.ExitCode = agentv1.ExecStateExited, &run.exitCode
	reply.TimedOut, reply.Cancelled = run.timedOut, run.cancelled
	reply.Stdout, reply.Stderr = stdout.stream(), stderr.stream()
	return run
}

// watchSession returns a channel closed when the session ends early: a signal
// (e.Stop) or a closed stdout. An SSH server does not signal a command without
// a terminal, so the executor writes an empty line now and then and watches
// for the write to fail. stdin cannot tell: it is closed after the request.
// done ends the writing before the reply is written.
func (e *executor) watchSession() (<-chan struct{}, func()) {
	stop, quit, written := make(chan struct{}), make(chan struct{}), make(chan struct{})
	end := sync.OnceFunc(func() { close(stop) })
	// A write can block on a session that stopped reading, so signals have
	// their own goroutine.
	go func() {
		select {
		case <-e.Stop:
			end()
		case <-quit:
		}
	}()
	go func() {
		defer close(written)
		tick := time.NewTicker(e.keepAlive)
		defer tick.Stop()
		for {
			select {
			case <-quit:
				return
			case <-tick.C:
				if _, err := e.Stdout.Write([]byte("\n")); err != nil {
					end()
					return
				}
			}
		}
	}()
	return stop, func() {
		close(quit)
		<-written
	}
}
