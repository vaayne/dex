package engine

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vaayne/dex/internal/dexoar"
)

// poolFakeTransport fakes the external dex-oar sidecar process, including the
// per-thread writer lock, so concurrent open/close mistakes surface as lockErrors.
type poolFakeTransport struct {
	mu sync.Mutex

	handles    map[string]string // handleID -> sessionID
	writers    map[string]string // sessionID -> handleID
	listeners  map[string]func(dexoar.SessionEvent)
	nextID     int
	opens      int
	lockErrors int
	closes     int
	compactN   int
	configureN int
	inputs     []string

	openGate      <-chan struct{}
	openEntered   chan struct{}
	openErr       func(dexoar.OpenParams) error
	closeGate     <-chan struct{}
	closeEntered  chan string
	closeErr      func(handleID string) error
	compactGate   <-chan struct{}
	compactEnter  chan struct{}
	compactErr    func(handleID string) error
	compactResult dexoar.ControlOutcome
	configResult  dexoar.ControlOutcome
}

func newPoolFakeTransport() *poolFakeTransport {
	return &poolFakeTransport{
		handles:       make(map[string]string),
		writers:       make(map[string]string),
		listeners:     make(map[string]func(dexoar.SessionEvent)),
		openEntered:   make(chan struct{}, 64),
		closeEntered:  make(chan string, 64),
		compactEnter:  make(chan struct{}, 64),
		compactResult: dexoar.ControlOutcome{Kind: "completed"},
		configResult:  dexoar.ControlOutcome{Kind: "accepted"},
	}
}

func (t *poolFakeTransport) Call(ctx context.Context, method string, params, out any) error {
	switch method {
	case "session.input":
		p, _ := params.(dexoar.InputParams)
		t.mu.Lock()
		sid := t.handles[p.HandleID]
		cb := t.listeners[p.HandleID]
		t.inputs = append(t.inputs, p.Text)
		t.mu.Unlock()
		if cb != nil {
			cb(dexoar.SessionEvent{HandleID: p.HandleID, SessionID: sid, Event: jsontext.Value(`{"kind":"text_delta","text":"ok"}`)})
			cb(dexoar.SessionEvent{HandleID: p.HandleID, SessionID: sid, Event: jsontext.Value(`{"kind":"turn_ended","outcome":{"kind":"completed"}}`)})
		}
		res, _ := out.(*dexoar.ControlOutcome)
		if res != nil {
			*res = dexoar.ControlOutcome{Kind: "accepted"}
		}
		return nil
	case "session.compact":
		p, _ := params.(dexoar.CompactParams)
		t.mu.Lock()
		t.compactN++
		gate := t.compactGate
		errFn := t.compactErr
		result := t.compactResult
		t.mu.Unlock()
		select {
		case t.compactEnter <- struct{}{}:
		default:
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if errFn != nil {
			return errFn(p.HandleID)
		}
		res, _ := out.(*dexoar.ControlOutcome)
		if res != nil {
			*res = result
		}
		return nil
	case "session.configure":
		t.mu.Lock()
		t.configureN++
		res := t.configResult
		t.mu.Unlock()
		outP, _ := out.(*dexoar.ControlOutcome)
		if outP != nil {
			*outP = res
		}
		return nil
	case "session.abort", "session.stopTask", "session.status", "session.resources", "session.contextBreakdown":
		return nil
	default:
		return nil
	}
}

func (t *poolFakeTransport) OpenSession(ctx context.Context, params dexoar.OpenParams, onEvent func(dexoar.SessionEvent)) (dexoar.OpenResult, error) {
	t.mu.Lock()
	if t.openErr != nil {
		err := t.openErr(params)
		t.mu.Unlock()
		return dexoar.OpenResult{}, err
	}
	gate := t.openGate
	t.mu.Unlock()

	if gate != nil {
		select {
		case t.openEntered <- struct{}{}:
		default:
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return dexoar.OpenResult{}, ctx.Err()
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextID++
	handleID := params.HandleID
	if handleID == "" {
		handleID = "h-" + strconv.Itoa(t.nextID)
	}
	sid := params.Resume
	if sid == "" {
		sid = "thread-" + strconv.Itoa(t.nextID)
	}
	if _, busy := t.writers[sid]; busy {
		t.lockErrors++
		return dexoar.OpenResult{}, &dexoar.RPCError{
			Code:    -32000,
			Message: "thread " + sid + " already has an active writer",
			Data:    jsontext.Value(`{"name":"SessionUnavailableError","reason":"in_use"}`),
		}
	}
	t.opens++
	t.handles[handleID] = sid
	t.writers[sid] = handleID
	t.listeners[handleID] = onEvent
	return dexoar.OpenResult{
		HandleID:  handleID,
		SessionID: sid,
		RuntimeID: params.RuntimeID,
		Capabilities: dexoar.OpenedCapabilities{
			Methods: dexoar.SessionMethodFlags{Compact: true, Configure: true},
		},
	}, nil
}

func (t *poolFakeTransport) CloseSession(ctx context.Context, handleID string) error {
	t.mu.Lock()
	t.closes++
	gate := t.closeGate
	errFn := t.closeErr
	t.mu.Unlock()
	select {
	case t.closeEntered <- handleID:
	default:
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if errFn != nil {
		if err := errFn(handleID); err != nil {
			return err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if sid, ok := t.handles[handleID]; ok {
		if t.writers[sid] == handleID {
			delete(t.writers, sid)
		}
		delete(t.handles, handleID)
	}
	delete(t.listeners, handleID)
	return nil
}

func (t *poolFakeTransport) Subscribe(string, func(dexoar.SessionEvent)) func() {
	return func() {}
}

func (t *poolFakeTransport) counts() (opens, closes, lockErrors int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.opens, t.closes, t.lockErrors
}

func (t *poolFakeTransport) setConfigResult(r dexoar.ControlOutcome) {
	t.mu.Lock()
	t.configResult = r
	t.mu.Unlock()
}

func (t *poolFakeTransport) setCloseGate(g <-chan struct{}) {
	t.mu.Lock()
	t.closeGate = g
	t.mu.Unlock()
}

func (t *poolFakeTransport) setCloseErr(fn func(string) error) {
	t.mu.Lock()
	t.closeErr = fn
	t.mu.Unlock()
}

func (t *poolFakeTransport) setOpenGate(g <-chan struct{}) {
	t.mu.Lock()
	t.openGate = g
	t.mu.Unlock()
}

func (t *poolFakeTransport) setOpenErr(fn func(dexoar.OpenParams) error) {
	t.mu.Lock()
	t.openErr = fn
	t.mu.Unlock()
}

func poolTestCaps() oarCapabilities {
	caps := new(oarCapabilities)
	caps.ManualCompaction = &dexoar.ManualCompaction{Kind: "supported", ActiveTurn: "reject"}
	return *caps
}

func poolTestHandle(api *dexoar.API, conn any, handleID, externalID, cwd string) *dexOARHandle {
	return &dexOARHandle{
		handleID: handleID,
		api:      api,
		conn:     conn,
		fp: dexOARFingerprint{
			runnerID:   "local",
			runtime:    "codex",
			cwd:        cwd,
			externalID: externalID,
		},
		mcpReady: true,
		openedCaps: dexoar.OpenedCapabilities{
			Methods: dexoar.SessionMethodFlags{Compact: true, Configure: true},
		},
	}
}

func TestDexOARPoolCompactBusyDuringOpening(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ref := Ref{BotID: "bot", ID: 11}

	t.Run("turn cold open", func(t *testing.T) {
		p := newDexOARPool()
		slot, h, reused, err := p.acquireForTurn(ctx, ref, "conn", dexOARFingerprint{}, false)
		if err != nil || slot == nil || h != nil || reused {
			t.Fatalf("acquireForTurn cold = (%p, %p, %v, %v)", slot, h, reused, err)
		}
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, _, _, cerr := p.acquireForCompact(cctx, ref, "conn", "local", "codex", "", "", true)
		if !errors.Is(cerr, ErrBusy) {
			t.Fatalf("compact during cold turn open err = %v, want ErrBusy", cerr)
		}
		// A second turn waits for the cold open rather than replacing the slot.
		type res struct {
			s *dexOARSlot
			h *dexOARHandle
		}
		done := make(chan res, 1)
		go func() {
			s2, h2, _, _ := p.acquireForTurn(cctx, ref, "conn", dexOARFingerprint{}, false)
			done <- res{s2, h2}
		}()
		h1 := poolTestHandle(nil, "conn", "handle-1", "sess-1", "")
		if !p.completeTurnOpen(ctx, ref, slot, h1, false) {
			t.Fatal("completeTurnOpen failed")
		}
		_ = p.releaseTurn(ctx, ref, slot, h1, true)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("waiting turn did not resume after cold open completed")
		}
		p.closeAll(ctx)
	})

	t.Run("cold compact open", func(t *testing.T) {
		p := newDexOARPool()
		slot, h, cold, err := p.acquireForCompact(ctx, ref, "conn", "local", "codex", "", "sess-ext", true)
		if err != nil || !cold || h != nil || slot == nil {
			t.Fatalf("cold compact slot = (%p, %p, %v, %v)", slot, h, cold, err)
		}
		_, _, _, cerr := p.acquireForCompact(ctx, ref, "conn", "local", "codex", "", "sess-ext", true)
		if !errors.Is(cerr, ErrBusy) {
			t.Fatalf("second cold compact err = %v, want ErrBusy", cerr)
		}
		_ = p.finishCompact(ctx, ref, slot, false)
		p.mu.Lock()
		_, exists := p.slots[ref]
		p.mu.Unlock()
		if exists {
			t.Fatal("empty cold compact slot leaked after finishCompact")
		}
	})
}

func TestDexOARPoolHotCompactBridgeTokenAndTurnOverlap(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		p := newDexOARPool()
		ref := Ref{BotID: "bot", ID: 12}
		fp := dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/w", externalID: "sess-1", bridgeCommand: "cmd", bridgeURL: "http://b", bridgeToken: "tok-1"}

		slot, _, _, err := p.acquireForTurn(ctx, ref, "conn", fp, false)
		if err != nil || slot == nil {
			t.Fatal("acquireForTurn failed", err)
		}
		h := poolTestHandle(nil, "conn", "h1", "sess-1", "/w")
		h.fp = fp
		if !p.completeTurnOpen(ctx, ref, slot, h, false) {
			t.Fatal("completeTurnOpen failed")
		}
		if err := p.releaseTurn(ctx, ref, slot, h, true); err != nil {
			t.Fatal("releaseTurn failed:", err)
		}

		cslot, ch, cold, err := p.acquireForCompact(ctx, ref, "conn", "local", "codex", "/w", "sess-1", false)
		if err != nil || cold || ch != h {
			t.Fatalf("warm compact acquire = (%p, %p, %v, %v)", cslot, ch, cold, err)
		}

		type turnRes struct {
			tok string
			h   *dexOARHandle
			red bool
		}
		turnCh := make(chan turnRes, 1)
		go func() {
			// Mirrors GrantCLIMCP (bridgeToken) followed by runDexOAR (acquireForTurn).
			tok := p.bridgeToken(ctx, ref, "cmd", "http://b")
			_, th, reused, _ := p.acquireForTurn(ctx, ref, "conn", fp, false)
			turnCh <- turnRes{tok, th, reused}
		}()
		synctest.Wait()
		// The goroutine is durably blocked on slot.waitCh, not yet returned.
		select {
		case tr := <-turnCh:
			t.Fatalf("turn/bridgeToken returned before hot compact finished: %+v", tr)
		default:
		}
		if err := p.finishCompact(ctx, ref, cslot, true); err != nil {
			t.Fatal("finishCompact failed:", err)
		}
		synctest.Wait()

		select {
		case tr := <-turnCh:
			if tr.tok != "tok-1" || !tr.red || tr.h != h {
				t.Fatalf("turn after compact did not reuse token and handle: %+v", tr)
			}
			if err := p.releaseTurn(ctx, ref, slot, h, true); err != nil {
				t.Fatal("releaseTurn failed:", err)
			}
		default:
			t.Fatal("turn did not finish after hot compact completed")
		}
		p.closeAll(ctx)
	})
}

func TestDexOARPoolNonRejectCompactTurnOverlapAndStop(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, tc := range []struct {
		name      string
		turnFirst bool
		stop      bool
	}{
		{"turn-first", true, false},
		{"compact-first", false, false},
		{"turn-first-stop", true, true},
		{"compact-first-stop", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr := newPoolFakeTransport()
			api := dexoar.NewAPI(tr)
			p := newDexOARPool()
			ref := Ref{BotID: "bot", ID: 13}
			fp := dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/w", externalID: "sess-1"}

			tslot, _, _, err := p.acquireForTurn(ctx, ref, "conn", fp, false)
			if err != nil {
				t.Fatal(err)
			}
			h := poolTestHandle(api, "conn", "h-live", "sess-1", "/w")
			if !p.completeTurnOpen(ctx, ref, tslot, h, false) {
				t.Fatal("completeTurnOpen failed")
			}
			cslot, ch, cold, err := p.acquireForCompact(ctx, ref, "conn", "local", "codex", "/w", "sess-1", true)
			if err != nil || cold || ch != h {
				t.Fatalf("active-turn compact acquire = (%p, %v, %v)", cslot, cold, err)
			}
			if tc.stop {
				p.evictIdle(ctx, ref)
			}
			if tc.turnFirst {
				if err := p.releaseTurn(ctx, ref, tslot, h, true); err != nil {
					t.Fatal("releaseTurn:", err)
				}
				if err := p.finishCompact(ctx, ref, cslot, true); err != nil {
					t.Fatal("finishCompact:", err)
				}
			} else {
				if err := p.finishCompact(ctx, ref, cslot, true); err != nil {
					t.Fatal("finishCompact:", err)
				}
				if err := p.releaseTurn(ctx, ref, tslot, h, true); err != nil {
					t.Fatal("releaseTurn:", err)
				}
			}
			_, closes, _ := tr.counts()
			wantCloses := 0
			if tc.stop {
				wantCloses = 1
			}
			if closes != wantCloses {
				t.Fatalf("closes = %d, want %d", closes, wantCloses)
			}
			p.closeAll(ctx)
			_, afterCloseAll, _ := tr.counts()
			if afterCloseAll != 1 {
				t.Fatalf("handle must be closed exactly once in total, got %d", afterCloseAll)
			}
		})
	}
}

func TestDexOARPoolNonRejectCompactFailureEvictsAfterTurn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, order := range []string{"compact-fail-first", "turn-end-first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			tr := newPoolFakeTransport()
			api := dexoar.NewAPI(tr)
			p := newDexOARPool()
			ref := Ref{BotID: "bot", ID: 14}
			fp := dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/w", externalID: "sess-fail"}

			tslot, _, _, err := p.acquireForTurn(ctx, ref, "conn", fp, false)
			if err != nil {
				t.Fatal(err)
			}
			h := poolTestHandle(api, "conn", "h-fail", "sess-fail", "/w")
			h.fp = fp
			if !p.completeTurnOpen(ctx, ref, tslot, h, false) {
				t.Fatal("completeTurnOpen failed")
			}
			cslot, _, cold, err := p.acquireForCompact(ctx, ref, "conn", "local", "codex", "/w", "sess-fail", true)
			if err != nil || cold {
				t.Fatalf("expected warm active compact, got cold=%v err=%v", cold, err)
			}

			finishCompact := func() {
				if err := p.finishCompact(ctx, ref, cslot, false); err != nil {
					t.Fatal("finishCompact:", err)
				}
			}
			releaseTurn := func() {
				if err := p.releaseTurn(ctx, ref, tslot, h, true); err != nil {
					t.Fatal("releaseTurn:", err)
				}
			}
			if order == "compact-fail-first" {
				finishCompact()
				_, closesMid, _ := tr.counts()
				if closesMid != 0 {
					t.Fatalf("compact failure closed active turn handle early: closes=%d", closesMid)
				}
				releaseTurn()
			} else {
				releaseTurn()
				_, closesMid, _ := tr.counts()
				if closesMid != 0 {
					t.Fatalf("releaseTurn closed handle while failed compact still running: closes=%d", closesMid)
				}
				finishCompact()
			}

			_, closes, _ := tr.counts()
			if closes != 1 {
				t.Fatalf("failed compact handle closes = %d, want 1", closes)
			}
			if _, _, ok := p.lookup(ref); ok {
				t.Fatal("failed compact handle was kept warm")
			}
			p.closeAll(ctx)
		})
	}
}

func TestDexOARPoolMismatchedHandlesAndCloseWindows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	seedIdle := func(t *testing.T, p *dexOARPool, tr *poolFakeTransport, ref Ref, fp dexOARFingerprint) *dexOARHandle {
		t.Helper()
		slot, _, _, err := p.acquireForTurn(ctx, ref, "conn-old", fp, false)
		if err != nil {
			t.Fatal(err)
		}
		h := poolTestHandle(dexoar.NewAPI(tr), "conn-old", "h-"+fp.externalID, fp.externalID, fp.cwd)
		h.fp = fp
		if !p.completeTurnOpen(ctx, ref, slot, h, false) {
			t.Fatal("completeTurnOpen failed")
		}
		_ = p.releaseTurn(ctx, ref, slot, h, true)
		return h
	}

	t.Run("mismatched cwd idle compact closes then cold opens", func(t *testing.T) {
		tr := newPoolFakeTransport()
		p := newDexOARPool()
		ref := Ref{BotID: "bot", ID: 21}
		old := seedIdle(t, p, tr, ref, dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/old", externalID: "sess-old"})
		slot, h, cold, err := p.acquireForCompact(ctx, ref, "conn-old", "local", "codex", "/new", "sess-old", true)
		if err != nil || !cold || h != nil || slot == nil {
			t.Fatalf("mismatched compact = (%p, %p, %v, %v)", slot, h, cold, err)
		}
		_, closes, _ := tr.counts()
		if closes != 1 {
			t.Fatalf("expected mismatched idle handle closed once, got %d (old=%p)", closes, old)
		}
		_ = p.finishCompact(ctx, ref, slot, true)
		p.closeAll(ctx)
	})

	t.Run("mismatched active handle not preempted", func(t *testing.T) {
		tr := newPoolFakeTransport()
		p := newDexOARPool()
		ref := Ref{BotID: "bot", ID: 22}
		slot, _, _, _ := p.acquireForTurn(ctx, ref, "conn-old", dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/old", externalID: "sess-a"}, false)
		h := poolTestHandle(dexoar.NewAPI(tr), "conn-old", "h-a", "sess-a", "/old")
		h.fp.externalID = "sess-a"
		p.completeTurnOpen(ctx, ref, slot, h, false)
		defer func() {
			_ = p.releaseTurn(ctx, ref, slot, h, true)
			p.closeAll(ctx)
		}()
		_, _, _, err := p.acquireForCompact(ctx, ref, "conn-new", "local", "codex", "/other", "sess-a", true)
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("mismatched active compact err = %v, want ErrBusy", err)
		}
		_, closes, _ := tr.counts()
		if closes != 0 {
			t.Fatalf("active handle closed on mismatch: %d", closes)
		}
	})

	for _, kind := range []string{"compact", "turn"} {
		t.Run("closing window slow close waits "+kind, func(t *testing.T) {
			runClosingWindow(t, kind, false)
		})
		t.Run("closing window non-ignorable close error redacted "+kind, func(t *testing.T) {
			runClosingWindow(t, kind, true)
		})
	}
}

func runClosingWindow(t *testing.T, kind string, wantErr bool) {
	t.Helper()
	sentinelClose := errors.New("synthetic close failure")
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		tr := newPoolFakeTransport()
		p := newDexOARPool()
		ref := Ref{BotID: "bot", ID: 23}
		fp := dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/w", externalID: "sess-close"}
		slot, _, _, err := p.acquireForTurn(ctx, ref, "conn", fp, false)
		if err != nil {
			t.Fatal(err)
		}
		h := poolTestHandle(dexoar.NewAPI(tr), "conn", "h-close", "sess-close", "/w")
		h.fp = fp
		h.sessionID = "old-secret-thread"
		if !p.completeTurnOpen(ctx, ref, slot, h, false) {
			t.Fatal("completeTurnOpen failed")
		}
		_ = p.releaseTurn(ctx, ref, slot, h, true)

		gate := make(chan struct{})
		tr.setCloseGate(gate)
		if wantErr {
			tr.setCloseErr(func(string) error {
				return fmt.Errorf("%w: close thread old-secret-thread failed", sentinelClose)
			})
		}
		doneClose := make(chan struct{})
		go func() {
			defer close(doneClose)
			p.evictIdle(ctx, ref)
		}()
		synctest.Wait()

		resCh := make(chan error, 1)
		go func() {
			if kind == "compact" {
				s, _, _, err := p.acquireForCompact(ctx, ref, "conn", "local", "codex", "/w", "sess-close", false)
				if err == nil && s != nil {
					_ = p.finishCompact(ctx, ref, s, false)
				}
				resCh <- err
				return
			}
			s, _, _, err := p.acquireForTurn(ctx, ref, "conn", dexOARFingerprint{runnerID: "local", runtime: "codex", cwd: "/w"}, false)
			if err == nil && s != nil {
				p.abortTurnOpen(ctx, ref, s)
			}
			resCh <- err
		}()
		synctest.Wait()
		select {
		case err := <-resCh:
			t.Fatalf("waiter returned %v before close finished", err)
		default:
		}

		close(gate)
		synctest.Wait()
		err = <-resCh
		<-doneClose
		if !wantErr {
			if err != nil {
				t.Fatalf("waiter got error after clean close: %v", err)
			}
			p.closeAll(ctx)
			return
		}
		if err == nil || !errors.Is(err, sentinelClose) {
			t.Fatalf("close error not propagated with cause: %v", err)
		}
		if strings.Contains(err.Error(), "old-secret-thread") || strings.Contains(err.Error(), "new-secret-thread") {
			t.Fatalf("close error leaked thread ID: %v", err)
		}
		p.closeAll(ctx)
	})
}

func TestDexOARPoolPreciseEvictionKeys(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := newDexOARPool()
	conv1 := Ref{BotID: "coordinator", ID: 101}
	conv2 := Ref{BotID: "coordinator", ID: 102}
	other := Ref{BotID: "other", ID: 103}
	legacy := Ref{BotID: "legacy-bot", ID: 104}

	register := func(ref Ref, h *dexOARHandle) {
		t.Helper()
		h.api = nil
		h.handleID = ""
		if !p.registerActive(ctx, ref, h) {
			t.Fatal("registerActive failed")
		}
		p.releaseIdle(ctx, ref, h)
	}
	h1 := poolTestHandle(nil, "c1", "", "s1", "/w")
	h1.runtimeKey, h1.profileBotID = "rt-project-a", "phys-shared"
	h2 := poolTestHandle(nil, "c1", "", "s2", "/w")
	h2.runtimeKey, h2.profileBotID = "rt-project-b", "phys-shared"
	h3 := poolTestHandle(nil, "c1", "", "s3", "/w")
	h3.runtimeKey, h3.profileBotID = "other", "phys-other"
	h4 := poolTestHandle(nil, "c1", "", "s4", "/w")
	h4.runtimeKey = ""
	register(conv1, h1)
	register(conv2, h2)
	register(other, h3)
	register(legacy, h4)

	// coordinator reload must not evict converted handles keyed by runtimeKey.
	p.evictBot(ctx, "coordinator")
	if _, _, ok := p.lookup(conv1); !ok {
		t.Fatal("coordinator reload evicted converted handle")
	}

	// Another runtime sharing physical storage must not be evicted.
	p.evictBot(ctx, "rt-project-a")
	if _, _, ok := p.lookup(conv1); ok {
		t.Fatal("evictDexOARBot missed matching runtimeKey")
	}
	if _, _, ok := p.lookup(conv2); !ok {
		t.Fatal("evictDexOARBot evicted another runtime sharing physical profile")
	}

	// Legacy fallback matches ref.BotID when runtimeKey is empty.
	p.evictBot(ctx, "legacy-bot")
	if _, _, ok := p.lookup(legacy); ok {
		t.Fatal("legacy handle not evicted by ref.BotID")
	}

	// RefreshConverted only evicts listed ids with matching profile/owner key.
	h2.profileBotID = "target-profile"
	p.evictConverted(ctx, "target-profile", []int64{conv1.ID})
	if _, _, ok := p.lookup(conv2); !ok {
		t.Fatal("RefreshConverted evicted id outside ids set")
	}
	p.evictConverted(ctx, "target-profile", []int64{conv2.ID})
	if _, _, ok := p.lookup(conv2); ok {
		t.Fatal("RefreshConverted missed matching profileBotID in ids")
	}
	if _, _, ok := p.lookup(other); !ok {
		t.Fatal("RefreshConverted evicted unrelated bot handle")
	}
	p.closeAll(ctx)
}

func TestDexOARSessionInUseClassification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"reason in_use", &dexoar.RPCError{Message: "busy", Data: jsontext.Value(`{"name":"SessionUnavailableError","reason":"in_use"}`)}, true},
		{"archived", &dexoar.RPCError{Message: "archived", Data: jsontext.Value(`{"name":"SessionUnavailableError","reason":"archived"}`)}, false},
		{"explicit other reason does not fallback", &dexoar.RPCError{Message: "already has an active writer", Data: jsontext.Value(`{"name":"SessionUnavailableError","reason":"other"}`)}, false},
		{"legacy active writer", &dexoar.RPCError{Message: "codex thread/resume failed: ALREADY has an active writer", Data: jsontext.Value(`{"name":"SessionUnavailableError"}`)}, true},
		{"legacy controlled", &dexoar.RPCError{Message: "Thread is Already Controlled On This Connection", Data: jsontext.Value(`{"name":"SessionUnavailableError"}`)}, true},
		{"other error name", &dexoar.RPCError{Message: "already has an active writer", Data: jsontext.Value(`{"name":"OtherError"}`)}, false},
		{"plain error", errors.New("already has an active writer"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isDexOARSessionInUse(tc.err); got != tc.want {
				t.Fatalf("isDexOARSessionInUse = %v, want %v", got, tc.want)
			}
			if tc.want && isDexOARResumeRefused(tc.err) {
				t.Fatal("in_use misclassified as resume refused")
			}
		})
	}
	archived := &dexoar.RPCError{Message: "archived", Data: jsontext.Value(`{"name":"SessionUnavailableError","reason":"archived"}`)}
	if !isDexOARResumeRefused(archived) {
		t.Fatal("archived SessionUnavailableError must retain resume-refused semantics")
	}
}

func TestRunDexOARTurnInUseKeepsAnchorAndRecovers(t *testing.T) {
	t.Parallel()
	a := coreEngine(t, Config{})
	ref := coreCreate(t, a, "bot", Options{CLI: true, Model: ModelRef{Provider: "p", ModelID: "m"}})
	ctx := t.Context()
	tr := newPoolFakeTransport()
	api := dexoar.NewAPI(tr)
	secretID := "secret-thread-77123"
	tr.setOpenErr(func(params dexoar.OpenParams) error {
		if params.Resume == secretID {
			return &dexoar.RPCError{
				Code:    -32000,
				Message: "codex thread/resume failed: thread " + secretID + " already has an active writer",
				Data:    jsontext.Value(`{"name":"SessionUnavailableError","reason":"in_use"}`),
			}
		}
		return nil
	})

	b := CLIBinding{Command: "codex", Runtime: "codex", Cwd: t.TempDir(), ExternalID: secretID}
	p := CLIPrompt{Request: CLIRequest{
		Ref: ref, Text: "hello", EntryKind: "dex.user",
		Target: &CLITarget{Model: ModelRef{Provider: "p", ModelID: "m"}},
	}}
	var replaces, unsents, busies atomic.Int32
	hooks := CLITurnHooks{
		SetExternalID: func(context.Context, string) error { return nil },
		ReplaceSession: func(context.Context, string) error {
			replaces.Add(1)
			return nil
		},
		OnUnsent:     func() { unsents.Add(1) },
		OnResumeBusy: func(context.Context) { busies.Add(1) },
	}

	_, failure := a.runDexOAR(ctx, api, "conn", b, p, CLIStream{}, hooks, poolTestCaps(), "")
	if failure != "The CLI thread is currently busy; try again shortly." {
		t.Fatalf("in_use failure = %q", failure)
	}
	if strings.Contains(failure, secretID) || replaces.Load() != 0 || unsents.Load() != 0 || busies.Load() != 1 {
		t.Fatalf("in_use side effects wrong: failure=%q replaces=%d unsents=%d busies=%d", failure, replaces.Load(), unsents.Load(), busies.Load())
	}

	// External writer releases: the same thread resumes and stays warm.
	tr.setOpenErr(nil)
	ans, failure := a.runDexOAR(ctx, api, "conn", b, p, CLIStream{}, hooks, poolTestCaps(), "")
	if failure != "" || ans != "ok" {
		t.Fatalf("recovery turn = (%q, %q)", ans, failure)
	}
	ans2, failure2 := a.runDexOAR(ctx, api, "conn", b, p, CLIStream{}, hooks, poolTestCaps(), "")
	if failure2 != "" || ans2 != "ok" {
		t.Fatalf("warm follow-up turn = (%q, %q)", ans2, failure2)
	}
	opens, _, lockErrs := tr.counts()
	if opens != 1 || lockErrs != 0 {
		t.Fatalf("in_use recovery reopened or locked: opens=%d lockErrors=%d", opens, lockErrs)
	}
	if pool := a.existingDexOARPool(); pool != nil {
		pool.closeAll(ctx)
	}
}

func TestRunDexOARColdOpenOverlapAndConfigureReopenRedaction(t *testing.T) {
	t.Parallel()

	t.Run("cold open in flight concurrent turn waits and reuses", func(t *testing.T) {
		a := coreEngine(t, Config{})
		ref := coreCreate(t, a, "bot", Options{CLI: true, Model: ModelRef{Provider: "p", ModelID: "m"}})
		ctx := t.Context()
		tr := newPoolFakeTransport()
		gate := make(chan struct{})
		tr.setOpenGate(gate)
		api := dexoar.NewAPI(tr)
		b := CLIBinding{Command: "codex", Runtime: "codex", Cwd: t.TempDir(), ExternalID: "sess-cold-1"}
		p := CLIPrompt{Request: CLIRequest{Ref: ref, Text: "t1", EntryKind: "dex.user", Target: &CLITarget{Model: ModelRef{Provider: "p", ModelID: "m"}}}}

		firstDone := make(chan string, 1)
		go func() {
			_, failure := a.runDexOAR(ctx, api, "conn", b, p, CLIStream{}, fixtureCLIHooks(&b), poolTestCaps(), "")
			firstDone <- failure
		}()
		select {
		case <-tr.openEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("first OpenSession not entered")
		}
		b2 := b
		secondDone := make(chan string, 1)
		go func() {
			_, failure := a.runDexOAR(ctx, api, "conn", b2, p, CLIStream{}, fixtureCLIHooks(&b2), poolTestCaps(), "")
			secondDone <- failure
		}()
		select {
		case f := <-secondDone:
			t.Fatalf("second turn returned during cold open: %q", f)
		default:
		}
		close(gate)
		if f := <-firstDone; f != "" {
			t.Fatal("first turn failed:", f)
		}
		// The concurrent turn either woke at OpenSession completion and saw turnActive
		// (ErrBusy), or ran after turn 1 released idle and reused the warm handle.
		secondFailure := <-secondDone
		if secondFailure != "" && !strings.Contains(secondFailure, ErrBusy.Error()) {
			t.Fatalf("second turn failed with unexpected error: %q", secondFailure)
		}
		// A subsequent turn after settlement reuses the same warm handle.
		b3 := b
		if _, f3 := a.runDexOAR(ctx, api, "conn", b3, p, CLIStream{}, fixtureCLIHooks(&b3), poolTestCaps(), ""); f3 != "" {
			t.Fatal("third turn failed:", f3)
		}
		opens, _, lockErrs := tr.counts()
		if opens != 1 || lockErrs != 0 {
			t.Fatalf("cold open overlap stats: opens=%d lockErrors=%d", opens, lockErrs)
		}
		if pool := a.existingDexOARPool(); pool != nil {
			pool.closeAll(ctx)
		}
	})

	t.Run("configure failure reopen close error redacted", func(t *testing.T) {
		a := coreEngine(t, Config{})
		ref := coreCreate(t, a, "bot", Options{CLI: true, Model: ModelRef{Provider: "p", ModelID: "m"}})
		ctx := t.Context()
		tr := newPoolFakeTransport()
		api := dexoar.NewAPI(tr)
		b := CLIBinding{Command: "codex", Runtime: "codex", Cwd: t.TempDir()}
		p1 := CLIPrompt{Request: CLIRequest{Ref: ref, Text: "t1", EntryKind: "dex.user", Target: &CLITarget{Model: ModelRef{Provider: "p", ModelID: "m1"}}}}
		hooks := fixtureCLIHooks(&b)
		if _, failure := a.runDexOAR(ctx, api, "conn", b, p1, CLIStream{}, hooks, poolTestCaps(), ""); failure != "" {
			t.Fatal("turn 1 failed:", failure)
		}
		if b.ExternalID == "" {
			t.Fatal("turn 1 did not set external ID")
		}
		oldExt := b.ExternalID
		tr.setConfigResult(dexoar.ControlOutcome{Kind: "rejected"})
		tr.setCloseErr(func(string) error {
			return errors.New("close denied for thread " + oldExt)
		})
		p2 := p1
		p2.Request.Target = &CLITarget{Model: ModelRef{Provider: "p", ModelID: "m2"}}
		_, failure := a.runDexOAR(ctx, api, "conn", b, p2, CLIStream{}, hooks, poolTestCaps(), "")
		if failure == "" || strings.Contains(failure, oldExt) {
			t.Fatalf("configure reopen close failure not redacted: %q (old=%s)", failure, oldExt)
		}
		// Slot must be cleaned up so the next turn can open cleanly.
		tr.setCloseErr(nil)
		tr.setConfigResult(dexoar.ControlOutcome{Kind: "accepted"})
		b3 := b
		if _, failure3 := a.runDexOAR(ctx, api, "conn", b3, p1, CLIStream{}, fixtureCLIHooks(&b3), poolTestCaps(), ""); failure3 != "" {
			t.Fatal("turn after failed reopen could not open:", failure3)
		}
		if pool := a.existingDexOARPool(); pool != nil {
			pool.closeAll(ctx)
		}
	})
}

// compactPoolScript is the shared fake external dex-oar sidecar for CompactDexOAR
// and runDexOAR pool tests. It models writer locks and the daemon opening-close
// contract (close during open waits for open completion and disposes the result).
const compactPoolScript = `
import fs from "node:fs";
import readline from "node:readline";
const stats = { opens: [], compacts: [], closes: [], closeHandles: [], inputs: [], lockErrors: 0 };
const save = () => fs.writeFileSync(process.env.STATS_FILE, JSON.stringify(stats));
save();
const ctrl = () => { try { return JSON.parse(fs.readFileSync(process.env.CTRL_FILE, "utf8")); } catch { return {}; } };
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (o) => process.stdout.write(JSON.stringify(o) + "\n");
const handles = new Map();
const owners = new Map();
const opening = new Map();
let seq = 0;
const timers = new Set();
const later = (gate, fn) => {
  const t = setInterval(() => {
    if (fs.existsSync(gate + ".release")) { clearInterval(t); timers.delete(t); fn(); }
  }, 10);
  timers.add(t);
};
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  const c = ctrl();
  switch (req.method) {
    case "runtime.installation":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available", version: "1.0" }, capabilities: { manualCompaction: { kind: "supported", activeTurn: "reject" } } }] });
      break;
    case "session.open": {
      let resolveDone;
      const entry = { canceled: false, done: new Promise((r) => { resolveDone = r; }) };
      opening.set(p.handleId, entry);
      const done = () => { if (opening.get(p.handleId) === entry) opening.delete(p.handleId); resolveDone(); };
      const finish = () => {
        const sid = p.resume || ("s" + (++seq));
        stats.opens.push({ handleId: p.handleId, resume: p.resume || "", sid });
        if (entry.canceled) {
          stats.closes.push(sid);
          stats.closeHandles.push(p.handleId);
          save();
          send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "session open canceled" } });
          done();
          return;
        }
        if (owners.has(sid)) {
          stats.lockErrors++;
          save();
          send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "thread " + sid + " already has an active writer", data: { name: "SessionUnavailableError", reason: "in_use" } } });
          done();
          return;
        }
        handles.set(p.handleId, sid);
        owners.set(sid, p.handleId);
        save();
        send({ jsonrpc: "2.0", id: req.id, result: { handleId: p.handleId, sessionId: sid, runtimeId: p.runtimeId, capabilities: { session: {}, methods: { compact: !c.openNoCompact } } } });
        done();
      };
      if (c.openError && p.resume) {
        done();
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: String(c.openError).replaceAll("{SID}", p.resume), data: c.openErrorData || undefined } });
        break;
      }
      if (c.openGate && p.resume === c.openGateResume) {
        fs.writeFileSync(c.openGate + ".started", "");
        later(c.openGate, finish);
      } else finish();
      break;
    }
    case "session.input": {
      const sid = handles.get(p.handleId);
      stats.inputs.push(p.text);
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: sid, event: { kind: "text_delta", text: "ok" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: sid, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    }
    case "session.compact": {
      const sid = handles.get(p.handleId) || "";
      stats.compacts.push(sid);
      save();
      const respond = () => {
        if (c.compactError) {
          send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: String(c.compactError).replaceAll("{SID}", sid), data: c.compactErrorData || { name: "RuntimeError" } } });
          return;
        }
        if (c.compactOutcome) {
          send({ jsonrpc: "2.0", id: req.id, result: JSON.parse(JSON.stringify(c.compactOutcome).replaceAll("{SID}", sid)) });
          return;
        }
        send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });
      };
      if (c.compactGate) {
        fs.writeFileSync(c.compactGate + ".started", sid);
        later(c.compactGate, respond);
      } else respond();
      break;
    }
    case "session.close": {
      const entry = opening.get(p.handleId);
      if (entry) {
        entry.canceled = true;
        entry.done.then(() => send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } }));
        break;
      }
      const sid = handles.get(p.handleId) || "";
      const respond = () => {
        handles.delete(p.handleId);
        if (sid && owners.get(sid) === p.handleId) owners.delete(sid);
        stats.closes.push(sid);
        stats.closeHandles.push(p.handleId);
        save();
        if (c.closeError) {
          send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: String(c.closeError).replaceAll("{SID}", sid) } });
          return;
        }
        send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      };
      if (c.closeGate) {
        fs.writeFileSync(c.closeGate + ".started", sid);
        later(c.closeGate, respond);
      } else respond();
      break;
    }
  }
});
rl.on("close", () => { for (const t of timers) clearInterval(t); process.exit(0); });
`

type compactPoolStats struct {
	Opens []struct {
		HandleID string `json:"handleId"`
		Resume   string `json:"resume"`
		Sid      string `json:"sid"`
	} `json:"opens"`
	Compacts     []string `json:"compacts"`
	Closes       []string `json:"closes"`
	CloseHandles []string `json:"closeHandles"`
	Inputs       []string `json:"inputs"`
	LockErrors   int      `json:"lockErrors"`
}

type compactPoolHarness struct {
	a         *Bots
	provider  string
	statsFile string
	ctrlFile  string
	pin       CLIBinding
}

func startCompactPoolHarness(t *testing.T) *compactPoolHarness {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "compact-helper.mjs")
	if err := os.WriteFile(script, []byte(compactPoolScript), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &compactPoolHarness{
		statsFile: filepath.Join(dir, "stats.json"),
		ctrlFile:  filepath.Join(dir, "ctrl.json"),
		provider:  "p-compact-harness",
	}
	h.a = coreEngine(t, Config{BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}})
	h.a.Catalog.SetDexOARConfig(dexoar.Config{ScriptPath: script, Env: []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + h.statsFile, "CTRL_FILE=" + h.ctrlFile}})
	op, err := h.a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: h.provider, API: "oar", Command: "dex-oar", Args: "supported", Models: []string{"m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%v err=%v", failures, err)
	}
	pin, err := h.a.pinCLI(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pin.Command, pin.Runtime = "dex-oar", "supported"
	h.pin = pin
	return h
}

func (h *compactPoolHarness) writeCtrl(t *testing.T, ctrl map[string]any) {
	t.Helper()
	data, err := json.Marshal(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	tmp := h.ctrlFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, h.ctrlFile); err != nil {
		t.Fatal(err)
	}
}

func (h *compactPoolHarness) waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for file %s", path)
		case <-ticker.C:
		}
	}
}

func (h *compactPoolHarness) stats(t *testing.T) compactPoolStats {
	t.Helper()
	var s compactPoolStats
	data, err := os.ReadFile(h.statsFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *compactPoolHarness) newBinding(ext string) CLIBinding {
	b := h.pin
	b.ExternalID = ext
	return b
}

func (h *compactPoolHarness) newRef(t *testing.T) Ref {
	t.Helper()
	return coreCreate(t, h.a, "bot", Options{CLI: true, Model: ModelRef{Provider: h.provider, ModelID: "m"}})
}

func (h *compactPoolHarness) runTurn(t *testing.T, ref Ref, b *CLIBinding) {
	t.Helper()
	ans, fail := h.a.PromptCLI(t.Context(), *b, CLIPrompt{Request: CLIRequest{Ref: ref, Target: &CLITarget{Model: ModelRef{Provider: h.provider, ModelID: "m"}}, Text: "hi", EntryKind: "dex.user"}}, CLIStream{}, fixtureCLIHooks(b))
	if fail != "" || ans != "ok" {
		t.Fatalf("turn failed: ans=%q fail=%q", ans, fail)
	}
}

func TestCompactDexOARConcurrentAndRedactionScript(t *testing.T) {
	t.Parallel()
	h := startCompactPoolHarness(t)
	cwd := h.pin.Cwd
	compact := func(ref Ref, b CLIBinding) error {
		_, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider)
		return err
	}

	t.Run("warm concurrent compact second ErrBusy and unsupported keeps handle", func(t *testing.T) {
		h.writeCtrl(t, map[string]any{})
		ref := h.newRef(t)
		b := h.newBinding("")
		h.runTurn(t, ref, &b)
		gate := filepath.Join(t.TempDir(), "cg")
		h.writeCtrl(t, map[string]any{"compactGate": gate})
		firstErr := make(chan error, 1)
		go func() { firstErr <- compact(ref, b) }()
		h.waitFile(t, gate+".started")
		if _, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider); !errors.Is(err, ErrBusy) {
			t.Fatalf("concurrent warm compact err = %v, want ErrBusy", err)
		}
		if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := <-firstErr; err != nil {
			t.Fatalf("first compact err: %v", err)
		}

		ref2 := h.newRef(t)
		b2 := h.newBinding("")
		h.writeCtrl(t, map[string]any{"openNoCompact": true})
		h.runTurn(t, ref2, &b2)
		closesBefore := len(h.stats(t).Closes)
		h.writeCtrl(t, map[string]any{})
		if _, err := h.a.CompactDexOAR(t.Context(), ref2, b2, h.provider); !errors.Is(err, ErrDexOARUnsupportedControl) {
			t.Fatalf("unsupported warm compact err = %v", err)
		}
		if after := len(h.stats(t).Closes); after != closesBefore {
			t.Fatalf("unsupported warm compact closed healthy handle: %d -> %d", closesBefore, after)
		}
		h.a.evictDexOARSession(t.Context(), ref)
		h.a.evictDexOARSession(t.Context(), ref2)
	})

	t.Run("cold concurrent compact second ErrBusy", func(t *testing.T) {
		h.writeCtrl(t, map[string]any{})
		ref := h.newRef(t)
		b := h.newBinding("cold-thread-abc")
		gate := filepath.Join(t.TempDir(), "cold-cg")
		h.writeCtrl(t, map[string]any{"compactGate": gate})
		first := make(chan error, 1)
		go func() { first <- compact(ref, b) }()
		h.waitFile(t, gate+".started")
		if err := compact(ref, b); !errors.Is(err, ErrBusy) {
			t.Fatalf("concurrent cold compact err = %v, want ErrBusy", err)
		}
		if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := <-first; err != nil {
			t.Fatalf("first cold compact: %v", err)
		}
	})

	t.Run("cold turn OpenSession in flight compact ErrBusy", func(t *testing.T) {
		h.writeCtrl(t, map[string]any{})
		ref := h.newRef(t)
		b := h.newBinding("open-gate-thread")
		gate := filepath.Join(t.TempDir(), "og")
		h.writeCtrl(t, map[string]any{"openGate": gate, "openGateResume": b.ExternalID})
		turnB := b
		turnDone := make(chan string, 1)
		go func() {
			_, failure := h.a.PromptCLI(t.Context(), turnB, CLIPrompt{Request: CLIRequest{Ref: ref, Target: &CLITarget{Model: ModelRef{Provider: h.provider, ModelID: "m"}}, Text: "hi", EntryKind: "dex.user"}}, CLIStream{}, fixtureCLIHooks(&turnB))
			turnDone <- failure
		}()
		h.waitFile(t, gate+".started")
		if err := compact(ref, b); !errors.Is(err, ErrBusy) {
			t.Fatalf("compact during OpenSession err = %v, want ErrBusy", err)
		}
		if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if f := <-turnDone; f != "" {
			t.Fatalf("turn failed after releasing open gate: %s", f)
		}
		h.a.evictDexOARSession(t.Context(), ref)
	})

	t.Run("close window CompactDexOAR and runDexOAR wait and avoid lock errors", func(t *testing.T) {
		h.writeCtrl(t, map[string]any{})
		ref := h.newRef(t)
		b := h.newBinding("")
		h.runTurn(t, ref, &b)
		bMismatch := b
		bMismatch.Cwd = filepath.Join(cwd, "sub")
		if err := os.MkdirAll(bMismatch.Cwd, 0o700); err != nil {
			t.Fatal(err)
		}
		if pm, err := h.a.pinCLI(t.Context(), bMismatch.Cwd); err == nil {
			bMismatch.HostKey = pm.HostKey
		}
		gate := filepath.Join(t.TempDir(), "close-gate")
		h.writeCtrl(t, map[string]any{"closeGate": gate})
		compactDone := make(chan error, 1)
		go func() { compactDone <- compact(ref, bMismatch) }()
		h.waitFile(t, gate+".started")

		turnB := b
		turnB.Cwd = bMismatch.Cwd
		turnDone := make(chan string, 1)
		go func() {
			_, failure := h.a.PromptCLI(t.Context(), turnB, CLIPrompt{Request: CLIRequest{Ref: ref, Target: &CLITarget{Model: ModelRef{Provider: h.provider, ModelID: "m"}}, Text: "after-close", EntryKind: "dex.user"}}, CLIStream{}, fixtureCLIHooks(&turnB))
			turnDone <- failure
		}()
		select {
		case err := <-compactDone:
			t.Fatalf("compact returned before close gate release: %v", err)
		case <-turnDone:
			t.Fatal("turn returned before close gate release")
		default:
		}
		if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-compactDone:
			if err != nil {
				t.Fatalf("compact after close window failed: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("compact hung after close release")
		}
		select {
		case f := <-turnDone:
			if f != "" {
				t.Fatalf("turn after close window failed: %s", f)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("turn hung after close release")
		}
		if s := h.stats(t); s.LockErrors != 0 {
			t.Fatalf("lockErrors after close window = %d, want 0", s.LockErrors)
		}
		h.a.evictDexOARSession(t.Context(), ref)
	})

	t.Run("non-ignorable old close error redacted in CompactDexOAR", func(t *testing.T) {
		h.writeCtrl(t, map[string]any{})
		ref := h.newRef(t)
		b := h.newBinding("")
		h.runTurn(t, ref, &b)
		oldExt := b.ExternalID
		h.writeCtrl(t, map[string]any{"closeError": "cannot close thread {SID}: writer old-thread-leak"})
		bMismatch := b
		bMismatch.Cwd = filepath.Join(cwd, "other-sub")
		if _, err := h.a.CompactDexOAR(t.Context(), ref, bMismatch, h.provider); err == nil || strings.Contains(err.Error(), oldExt) {
			t.Fatalf("close error leaked old thread ID (%s): %v", oldExt, err)
		}
		h.writeCtrl(t, map[string]any{})
		h.a.evictDexOARSession(t.Context(), ref)
	})

	t.Run("cold compact cancel cleans slot and closes temp handle", func(t *testing.T) {
		h.writeCtrl(t, map[string]any{})
		ref := h.newRef(t)
		secret := "cancel-secret-thread-55"
		b := h.newBinding(secret)
		gate := filepath.Join(t.TempDir(), "cancel-cg")
		h.writeCtrl(t, map[string]any{"compactGate": gate})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		errCh := make(chan error, 1)
		go func() {
			_, err := h.a.CompactDexOAR(ctx, ref, b, h.provider)
			errCh <- err
		}()
		h.waitFile(t, gate+".started")
		closesBefore := len(h.stats(t).Closes)
		cancel()
		select {
		case err := <-errCh:
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf("canceled cold compact err = %v (must be non-nil and redacted)", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("canceled cold compact did not return")
		}
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for len(h.stats(t).Closes) == closesBefore {
			select {
			case <-deadline.C:
				t.Fatal("canceled cold compact leaked temporary handle without CloseSession")
			case <-ticker.C:
			}
		}
		h.writeCtrl(t, map[string]any{})
		if out, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider); err != nil || out.Kind != "completed" {
			t.Fatalf("cold compact after cancel = (%+v, %v)", out, err)
		}
	})

	t.Run("in_use and RPC errors and failure outcomes never leak thread ID", func(t *testing.T) {
		ref := h.newRef(t)
		secret := "thread-secret-leak-993"
		b := h.newBinding(secret)

		h.writeCtrl(t, map[string]any{
			"openError":     "resume failed: thread {SID} already has an active writer",
			"openErrorData": map[string]any{"name": "SessionUnavailableError", "reason": "in_use"},
		})
		if _, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider); err == nil || !errors.Is(err, ErrBusy) || strings.Contains(err.Error(), secret) {
			t.Fatalf("cold open in_use compact error = %v (want ErrBusy, redacted)", err)
		}

		h.writeCtrl(t, map[string]any{"openError": "transport exploded for thread {SID}"})
		if _, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider); err == nil || strings.Contains(err.Error(), secret) || errors.Is(err, ErrBusy) {
			t.Fatalf("cold open generic error = %v", err)
		}

		h.writeCtrl(t, map[string]any{
			"compactError":     "compact busy on {SID}",
			"compactErrorData": map[string]any{"name": "SessionUnavailableError", "reason": "in_use"},
		})
		if _, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider); err == nil || !errors.Is(err, ErrBusy) || strings.Contains(err.Error(), secret) {
			t.Fatalf("compact RPC in_use error = %v", err)
		}

		h.writeCtrl(t, map[string]any{
			"compactOutcome": map[string]any{"kind": "rejected", "code": "code-{SID}", "reason": "reason-{SID}", "failure": "fail-{SID}"},
		})
		out, err := h.a.CompactDexOAR(t.Context(), ref, b, h.provider)
		if err != nil {
			t.Fatalf("failure outcome returned err: %v", err)
		}
		joined := out.Code + out.Reason + out.Failure
		if strings.Contains(joined, secret) || !strings.Contains(joined, "[redacted]") {
			t.Fatalf("failure outcome fields not redacted: %+v", out)
		}
		h.writeCtrl(t, map[string]any{})
	})
}

func TestDexOARLocalOpenCancelCleansLateWriter(t *testing.T) {
	t.Parallel()
	h := startCompactPoolHarness(t)
	for _, mode := range []string{"compact-pooled", "compact-unpooled", "turn-pooled", "turn-unpooled"} {
		t.Run(mode, func(t *testing.T) {
			h.writeCtrl(t, map[string]any{})
			secretThread := "late-secret-" + mode
			b := h.newBinding(secretThread)
			gate := filepath.Join(t.TempDir(), "gate")
			h.writeCtrl(t, map[string]any{"openGate": gate, "openGateResume": secretThread})

			pooled := strings.HasSuffix(mode, "-pooled")
			var ref Ref
			if pooled {
				ref = h.newRef(t)
			} else {
				ref = Ref{BotID: "bot", ID: 0}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			errCh := make(chan error, 1)
			go func() {
				if strings.HasPrefix(mode, "compact") {
					_, err := h.a.CompactDexOAR(ctx, ref, b, h.provider)
					errCh <- err
					return
				}
				bc := b
				_, failure := h.a.PromptCLI(ctx, bc, CLIPrompt{Request: CLIRequest{Ref: ref, Target: &CLITarget{Model: ModelRef{Provider: h.provider, ModelID: "m"}}, Text: "prompt during open", EntryKind: "dex.user"}}, CLIStream{}, fixtureCLIHooks(&bc))
				if failure != "" {
					errCh <- errors.New(failure)
				} else {
					errCh <- nil
				}
			}()
			h.waitFile(t, gate+".started")
			cancel()
			if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-errCh:
				if err == nil || strings.Contains(err.Error(), secretThread) {
					t.Fatalf("canceled OpenSession err = %v (want non-nil, no thread ID)", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("canceled OpenSession caller did not return")
			}

			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				st := h.stats(t)
				foundHandle, foundClose := false, false
				for _, o := range st.Opens {
					if o.Resume == secretThread && slices.Contains(st.CloseHandles, o.HandleID) {
						foundHandle = true
					}
				}
				if slices.Contains(st.Closes, secretThread) {
					foundClose = true
				}
				if foundHandle && foundClose {
					break
				}
				select {
				case <-deadline.C:
					t.Fatalf("late writer close RPC not observed: %+v", st)
				case <-ticker.C:
				}
			}

			h.writeCtrl(t, map[string]any{})
			followRef := h.newRef(t)
			if out, err := h.a.CompactDexOAR(t.Context(), followRef, b, h.provider); err != nil || out.Kind != "completed" {
				t.Fatalf("follow-up compact after cancel = (%+v, %v)", out, err)
			}
			h.runTurn(t, followRef, &b)
			if after := h.stats(t); after.LockErrors != 0 {
				t.Fatalf("lockErrors after late writer cleanup = %d, want 0: %+v", after.LockErrors, after)
			}
			h.a.evictDexOARSession(t.Context(), followRef)
		})
	}
}
