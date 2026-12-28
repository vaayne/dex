package server

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/settings"
)

type oarRuntimesResponse struct {
	api.ListOarRuntimesResponseObject
}

func (s oarRuntimesResponse) VisitListOarRuntimesResponse(w http.ResponseWriter) error {
	w.Header().Set("Cache-Control", "no-store")
	return s.ListOarRuntimesResponseObject.VisitListOarRuntimesResponse(w)
}

func (h *accountHandler) ListOarRuntimes(ctx context.Context, req api.ListOarRuntimesRequestObject) (api.ListOarRuntimesResponseObject, error) {
	if req.Body == nil || req.Body.RunnerId == "" {
		return nil, errInvalid
	}
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	runtimes, err := chat.OARRuntimes(ctx, req.Body.RunnerId)
	if err != nil {
		status, message := oarFailure(err, "Could not detect OAR runtimes on the selected Runner.")
		return oarRuntimesResponse{api.ListOarRuntimesdefaultJSONResponse{
			StatusCode: status,
			Body:       api.Error{Error: message},
		}}, nil
	}
	response := api.ListOarRuntimes200JSONResponse{Runtimes: make([]api.OarRuntime, len(runtimes))}
	for i, runtime := range runtimes {
		response.Runtimes[i] = api.OarRuntime{
			Id: runtime.ID, Installation: runtime.Installation, Version: optional(runtime.Version),
			Command: optional(runtime.Command), Status: optional(runtime.Status),
		}
	}
	return oarRuntimesResponse{response}, nil
}

func (h *accountHandler) SetupOar(ctx context.Context, req api.SetupOarRequestObject) (api.SetupOarResponseObject, error) {
	body := req.Body
	if body == nil || body.RunnerId == "" || body.RuntimeId == "" || !body.Action.Valid() ||
		(body.Line != nil && (body.Action != api.Install || !body.Line.Valid())) {
		return nil, errInvalid
	}
	var line string
	if body.Line != nil {
		line = string(*body.Line)
	}
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	target, err := chat.AuthorizeOARTarget(ctx, body.RunnerId)
	if err != nil {
		return nil, err
	}
	return oarSetupStream{
		ctx: ctx,
		run: func(emit func(engine.OAREvent) error) error {
			return chat.SetupOAR(ctx, target, string(body.Action), body.RuntimeId, line, emit)
		},
	}, nil
}

type oarSetupStream struct {
	ctx context.Context
	run func(func(engine.OAREvent) error) error
}

func (s oarSetupStream) VisitSetupOarResponse(w http.ResponseWriter) error {
	rc := http.NewResponseController(w)
	header := w.Header()
	header.Set("Content-Type", "application/x-ndjson")
	header.Set("Cache-Control", "no-store, no-transform")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	enc := jsontext.NewEncoder(w)
	send := func(event api.OarEvent) error {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
		if err := json.MarshalEncode(enc, event); err != nil {
			return err
		}
		return rc.Flush()
	}

	var manual bool
	var responseErr error
	err := s.run(func(event engine.OAREvent) error {
		kind := api.OarEventKind(event.Kind)
		manual = kind == api.OarEventKindManual
		responseErr = send(api.OarEvent{Kind: kind, Url: optional(event.URL), Code: optional(event.Code)})
		return responseErr
	})
	select {
	case <-s.ctx.Done():
		return nil
	default:
	}
	if responseErr != nil || manual {
		return responseErr
	}
	if err != nil {
		_, message := oarFailure(err, "Could not complete OAR setup on the selected Runner.")
		return send(api.OarEvent{Kind: api.OarEventKindError, Message: &message})
	}
	return send(api.OarEvent{Kind: api.OarEventKindDone})
}

func oarFailure(err error, fallback string) (int, string) {
	switch {
	case errors.Is(err, account.ErrDenied), errors.Is(err, runner.ErrRunnerDenied):
		return http.StatusForbidden, "Runner access denied."
	case errors.Is(err, dexoar.ErrNodeNotFound):
		return http.StatusBadGateway, "Node.js 24 or newer is required on the selected Runner."
	case errors.Is(err, dexoar.ErrNodeUnsupported):
		return http.StatusBadGateway, "Upgrade Node.js to version 24 or newer on the selected Runner."
	case errors.Is(err, outbound.ErrDexOARUnsupported):
		return http.StatusBadGateway, "Update dex-agent on the selected Runner to use OAR."
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, runner.ErrNotFound), errors.Is(err, settings.ErrNotFound):
		return http.StatusNotFound, "Runner not found."
	case errors.Is(err, runner.ErrUnavailable):
		return http.StatusServiceUnavailable, "The selected Runner is unavailable."
	case errors.Is(err, engine.ErrInvalidInput):
		return http.StatusBadRequest, "Choose a valid OAR runtime and setup action."
	default:
		return http.StatusBadGateway, fallback
	}
}
