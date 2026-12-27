package remote

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"time"
)

type pipes struct {
	io.ReadCloser
	io.WriteCloser
	cmd  *exec.Cmd
	stop context.CancelFunc
}

func (p *pipes) Close() error {
	_ = p.WriteCloser.Close()
	_ = p.ReadCloser.Close()
	defer p.stop()
	timer := time.AfterFunc(2*time.Second, p.stop)
	defer timer.Stop()
	return p.cmd.Wait()
}

// Start runs the configured daemon command. Close the connection to stop the daemon.
func Start(ctx context.Context, program string, args ...string) (*Connection, error) {
	return Connect(ctx, func(ctx context.Context, token string) (io.ReadWriteCloser, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lifetime, stop := context.WithCancel(context.WithoutCancel(ctx))
		cmd := exec.CommandContext(lifetime, program, append(args, "serve", "--token", token)...) //nolint:gosec // The host chooses the command.
		in, err := cmd.StdinPipe()
		if err != nil {
			stop()
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			stop()
			return nil, errors.Join(err, in.Close())
		}
		if err := cmd.Start(); err != nil {
			stop()
			return nil, errors.Join(err, in.Close(), out.Close())
		}
		return &pipes{ReadCloser: out, WriteCloser: in, cmd: cmd, stop: stop}, nil
	})
}
