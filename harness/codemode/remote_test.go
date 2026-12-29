package codemode_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/codemode"
)

func TestRemoteSandboxCallsHost(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	worker, err := codemode.NewSandbox(codemode.SandboxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	current := worker.Fingerprint()
	_, settings, _ := strings.Cut(current, ";")
	oldEngine := "moejs v0.1.1;" + settings
	for _, fingerprint := range []string{current, oldEngine} {
		stopped := make(chan error, 1)
		var calls atomic.Int32
		client, err := codemode.NewSandbox(codemode.SandboxOptions{
			Remote: &codemode.Remote{Fingerprint: fingerprint, Dial: func(ctx context.Context) (io.ReadWriteCloser, error) {
				host, server := net.Pipe()
				go func() { stopped <- worker.ServeRemote(ctx, server) }()
				return host, nil
			}},
			Tools: []codemode.Tool{{Name: "echo", Execute: func(_ context.Context, b json.RawMessage) (json.RawMessage, error) { calls.Add(1); return b, nil }}},
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.Execute(ctx, `const [a,b]=await Promise.all([tools.echo({value:3}),tools.echo({value:4})]);store("total",a.value+b.value);return load("total")`, codemode.ExecuteOptions{})
		client.Close()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-stopped:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if fingerprint == oldEngine {
			if result.OK || result.Error == nil || !strings.Contains(result.Error.Message, "fingerprint") || calls.Load() != 0 {
				t.Fatalf("obsolete worker: %+v", result)
			}
		} else if !result.OK || string(result.Value) != "7" || calls.Load() != 2 {
			t.Fatalf("worker: %+v %v", result, result.Error)
		}
	}
}

func TestRemoteCancellationReleasesWorker(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	worker, err := codemode.NewSandbox(codemode.SandboxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	stopped := make(chan struct{})
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	client, err := codemode.NewSandbox(codemode.SandboxOptions{
		Remote: &codemode.Remote{Fingerprint: worker.Fingerprint(), Dial: func(context.Context) (io.ReadWriteCloser, error) {
			a, b := net.Pipe()
			go func() { defer close(stopped); _ = worker.ServeRemote(ctx, b) }()
			return a, nil
		}},
		Tools: []codemode.Tool{{Name: "wait", Execute: func(call context.Context, _ json.RawMessage) (json.RawMessage, error) {
			cancel()
			<-call.Done()
			return nil, call.Err()
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	result, err := client.Execute(run, "await tools.wait({})", codemode.ExecuteOptions{})
	if err != nil || result.OK || result.Error == nil || result.Error.Kind != codemode.ErrorAborted {
		t.Fatalf("cancel: %+v %v", result, err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("remote worker did not stop")
	}
}
