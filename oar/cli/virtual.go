package cli

import (
	"context"
	"io"
	"os"
	"sync"
	"time"
)

func StartVirtual(ctx context.Context, run func(context.Context, io.Writer, io.Writer) int) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmdCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	stderr := new(stderrTail)
	done := make(chan struct{})
	var mu sync.Mutex
	exitCode := 0
	finished := false
	go func() {
		defer close(done)
		code := run(cmdCtx, writer, stderr)
		mu.Lock()
		exitCode, finished = code, true
		mu.Unlock()
		_ = writer.Close()
	}()
	var once sync.Once
	var result Result
	stop := func(graceful bool) Result {
		once.Do(func() {
			if graceful {
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					cancel()
					_ = reader.Close()
					select {
					case <-done:
					case <-time.After(6 * time.Second):
					}
				}
			} else {
				cancel()
				_ = reader.Close()
				select {
				case <-done:
				case <-time.After(8 * time.Second):
				}
			}
			cancel()
			mu.Lock()
			code, ok := exitCode, finished
			mu.Unlock()
			result = Result{GroupGone: ok, ExitCode: code, Stderr: stderr.String()}
		})
		return result
	}
	return &Process{Stdout: reader, PGID: os.Getpid(), stop: stop}, nil
}
