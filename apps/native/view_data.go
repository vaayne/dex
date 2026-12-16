package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"reflect"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func loadJSON[T any](ctx context.Context, client *workspaceClient, path string) (T, error) {
	var value T
	err := client.doJSON(ctx, http.MethodGet, path, nil, &value)
	return value, err
}

func postCurrent(ctx context.Context, cx *core.Scope, apply func()) {
	cx.Post(func() {
		if ctx.Err() == nil {
			apply()
		}
	})
}

type viewData[T any] struct {
	value   *core.Signal[*T]
	problem *core.Signal[string]
	refresh func()
}

func watchView[T any](cx *core.Scope, s *workspaceShell, topic string, fetch func(context.Context) (T, error)) viewData[T] {
	ctx := cx.Context()
	value := core.NewSignal[*T](cx, nil)
	problem := core.NewSignal(cx, "")
	wake := make(chan struct{}, 1)
	refresh := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
			if ctx.Err() != nil {
				return
			}
			loaded, err := fetch(ctx)
			postCurrent(ctx, cx, func() {
				if errors.Is(err, errDexAuthRequired) {
					s.authExpired()
					return
				}
				if err != nil {
					problem.Set(viewError(err))
					return
				}
				// A topic can change without changing this resource. Keep the
				// current input and click targets mounted for identical results.
				if previous := value.GetUntracked(); previous == nil || !reflect.DeepEqual(*previous, loaded) {
					value.Set(&loaded)
				}
				problem.Set("")
			})
		}
	}()
	if topic != "" {
		s.store.listen(cx, topic, refresh)
	}
	refresh()
	return viewData[T]{value, problem, refresh}
}

func (v viewData[T]) feedback(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return v.value.Get() == nil || v.problem.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			core.Text{ContentFunc: func() string {
				if v.problem.Get() != "" {
					return v.problem.Get()
				}
				return locales.Loading(cx)
			}, Style: ui.TypeBody},
			core.Show{When: func() bool { return v.problem.Get() != "" }, Then: func(*core.Scope) core.Node { return ui.Button{Text: locales.Retry(cx), OnPress: v.refresh} }},
		}}
	}}
}

func viewError(err error) string {
	if conflict, ok := errors.AsType[*workspaceConflictError](err); ok {
		var body api.Error
		if json.Unmarshal(conflict.Body, &body) == nil && body.Error != "" {
			return body.Error
		}
	}
	return err.Error()
}

type viewAction struct {
	cx      *core.Scope
	ctx     context.Context
	shell   *workspaceShell
	busy    *core.Signal[bool]
	problem *core.Signal[string]
}

func newViewAction(cx *core.Scope, s *workspaceShell) viewAction {
	return viewAction{cx, cx.Context(), s, core.NewSignal(cx, false), core.NewSignal(cx, "")}
}

func (a viewAction) run(work func(context.Context) error, done func(error)) {
	if a.busy.GetUntracked() {
		return
	}
	ctx := a.ctx
	a.busy.Set(true)
	a.problem.Set("")
	go func() {
		err := work(ctx)
		postCurrent(ctx, a.cx, func() {
			a.busy.Set(false)
			if errors.Is(err, errDexAuthRequired) {
				a.shell.authExpired()
				return
			}
			if err != nil {
				a.problem.Set(viewError(err))
			}
			if done != nil {
				done(err)
			}
		})
	}()
}

func (a viewAction) feedback() core.Node {
	return core.Show{When: func() bool { return a.problem.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{ContentFunc: a.problem.Get, LiveRegion: core.LiveRegionPolite, Style: ui.TypeCaption, StyleFunc: ui.Colored(ui.ColorsOf(a.cx).Danger)}
	}}
}

func viewDialog(cx *core.Scope, title string, open *core.Signal[bool], disabled func() bool, children, actions []core.Node) core.Node {
	return nativeDialog{Title: title, Open: open.Get, OnOpenChange: func(next bool, _ base.Reason) {
		if disabled == nil || !disabled() {
			open.Set(next)
		}
	}, StyleFunc: func() core.Style {
		if !ui.Touch(cx) {
			return core.Style{}
		}
		env := cx.Env()
		kb := env.KeyboardHeight()
		if kb <= 0 {
			return core.Style{}
		}
		safe := env.SafeArea()
		return core.Style{
			MaxHeight: core.Pt(max(core.Points(200), env.Window().Height-safe.Top-12)),
			Padding:   core.Edges{Bottom: max(core.Points(0), kb-safe.Bottom)},
		}
	}, Children: children,
		Footer: append([]core.Node{ui.Button{Text: locales.NavCancel(cx), Variant: ui.ButtonGhost, Disabled: disabled, OnPress: func() { open.Set(false) }}}, actions...),
	}
}

func viewScroll(id string, nodes ...core.Node) core.Scroll {
	return core.Scroll{TestID: id, Style: ui.FillRest, Children: []core.Node{core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(820), AlignSelf: core.AlignCenter, Padding: core.All(16), Gap: 16}, Children: nodes}}}
}
