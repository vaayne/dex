package vmbudget

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/codemode"
)

func TestUserRunsFourCodemodeCallsWithFourPluginVMs(t *testing.T) {
	// Given real sandboxes with four code mode calls, each waiting in one plugin VM.
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	started := make(chan struct{}, 4)
	data := t.TempDir()
	leafOptions := PluginOptions(data)
	leafOptions.Tools = []codemode.Tool{{Name: "wait", Execute: func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}}}
	leaf, err := codemode.NewSandbox(leafOptions)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = leaf.Close() }()
	outerOptions := Options(data)
	outerOptions.Tools = []codemode.Tool{{Name: "plugin_call", Execute: func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		result, err := leaf.Execute(ctx, "return await tools.wait({});", codemode.ExecuteOptions{TimeoutMs: 40_000})
		if err == nil && !result.OK {
			err = errors.New(result.Error.Message)
		}
		return nil, err
	}}}
	outer, err := codemode.NewSandbox(outerOptions)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outer.Close() }()
	turn, stop := context.WithCancel(ctx)
	defer stop()
	type outcome struct {
		result codemode.Result
		err    error
	}
	stopped := make(chan outcome, 4)
	for range 4 {
		go func() {
			result, err := outer.Execute(turn, "return await tools.plugin_call({});", codemode.ExecuteOptions{TimeoutMs: 40_000})
			stopped <- outcome{result, err}
		}()
	}
	for range 4 {
		select {
		case <-started:
		case result := <-stopped:
			if result.result.Error != nil {
				t.Fatalf("nested execution could not start: %s", result.result.Error.Message)
			}
			t.Fatalf("nested execution stopped early: %v", result.err)
		case <-ctx.Done():
			t.Fatal("the four plugin VMs did not start")
		}
	}

	// When another VM tries to enter either pool, Dex rejects it without waiting.
	for _, opts := range []codemode.SandboxOptions{outerOptions, leafOptions} {
		release, err := opts.AcquireWorker()
		if err == nil {
			release()
		}
		if !errors.Is(err, ErrFull) {
			t.Fatalf("a fifth VM was admitted: %v", err)
		}
	}
	if Available() || PluginAvailable() {
		t.Fatal("the admission precheck did not see both full pools")
	}

	// Then ending the turns releases both pools.
	stop()
	for range 4 {
		select {
		case <-stopped:
		case <-ctx.Done():
			t.Fatal("the outer VM did not stop")
		}
	}
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for len(workers) != 0 || len(pluginWorkers) != 0 {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("VM slots did not release after cancellation")
		}
	}
}
