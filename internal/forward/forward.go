// Package forward hands a signed privileged request to the host's root
// executor service (ADR-0007) and reads its reply. It verifies nothing and runs
// nothing: the service decides. Both the resident agent and ephemeral mode use
// it.
package forward

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"runtime"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// SocketPath is where the root executor service listens.
const SocketPath = "/run/machinarchy/executor.sock"

// maxReplyStream bounds what is read back: one reply and its keep-alive lines.
const maxReplyStream = agentv1.MaxExecReplyBytes + 64<<10

// Errors of Forward. With ErrMissing and ErrDenied nothing was sent; with
// ErrReplyLost the outcome is unknown.
var (
	ErrMissing   = errors.New("the host has no root executor service")
	ErrDenied    = errors.New("this user may not use the root executor service")
	ErrReplyLost = errors.New("no reply from the root executor service")
)

// Client reaches the service. The zero value is ready to use.
type Client struct {
	// Path is "" for SocketPath.
	Path string
	// Executable is sent for executor.upgrade; "" is this process's own.
	Executable string
}

// Forward sends the envelope, then secrets as a second line when there are
// any, and for executor.upgrade the executable, and returns the reply. Cancelling ctx closes the connection, which makes the
// service stop what it runs. Nothing is retried.
func (c Client) Forward(ctx context.Context, envelope []byte, task string, secrets []byte) (agentv1.ExecReply, error) {
	var none agentv1.ExecReply
	// One line: the signed body is base64, so compacting changes nothing signed.
	var line bytes.Buffer
	if err := json.Compact(&line, envelope); err != nil || line.Len() >= agentv1.MaxCommandMessageBytes {
		return none, fmt.Errorf("%w: envelope", agentv1.ErrInvalidMessage)
	}
	line.WriteByte('\n')
	if len(secrets) > 0 {
		if bytes.IndexByte(secrets, '\n') >= 0 {
			return none, fmt.Errorf("%w: secret values", agentv1.ErrInvalidMessage)
		}
		line.Write(secrets)
		line.WriteByte('\n')
	}
	var build *os.File
	if task == agentv1.TaskExecutorUpgrade {
		file, err := c.openExecutable()
		if err != nil {
			return none, fmt.Errorf("open the executor build: %w", err)
		}
		defer func() { _ = file.Close() }()
		build = file
	}
	path := c.Path
	if path == "" {
		path = SocketPath
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return none, ctx.Err()
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EPERM):
		return none, ErrDenied
	default:
		return none, ErrMissing
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	// A failed write is not the end: the service may have refused early, and its
	// reply is still there to read.
	if _, err := conn.Write(line.Bytes()); err == nil && build != nil {
		_, _ = io.Copy(conn, io.LimitReader(build, agentv1.MaxExecutorBytes)) //nolint:errcheck // the service checks size and checksum
	}
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite() //nolint:errcheck // the reply read shows a broken connection
	}
	// A read error after the reply line does not lose the reply.
	output, _ := io.ReadAll(io.LimitReader(conn, maxReplyStream)) //nolint:errcheck // an incomplete reply does not parse
	reply, err := agentv1.ParseExecReply(output)
	if err != nil {
		return none, ErrReplyLost
	}
	return reply, nil
}

func (c Client) openExecutable() (*os.File, error) {
	path := c.Executable
	switch {
	case path != "":
	case runtime.GOOS == "linux":
		path = "/proc/self/exe" // still this build after an upgrade of the file
	default:
		own, err := os.Executable()
		if err != nil {
			return nil, err
		}
		path = own
	}
	return os.Open(path) //nolint:gosec // G304: this process's own executable
}
