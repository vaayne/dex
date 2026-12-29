package settings

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/preview"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func (s *Service) LoadPreview(ctx context.Context, addr netip.AddrPort, auth bool) error {
	saved, err := s.q.GetPreviewSettings(ctx)
	if err != nil {
		return err
	}
	var cfg preview.Config
	if saved.PreviewDomain != "" || saved.PreviewConsole != "" {
		if !auth {
			return errors.New("saved previews require --require-token")
		}
		cfg, err = preview.ParseConfig(saved.PreviewDomain, saved.PreviewConsole)
		if err != nil {
			return err
		}
		if cfg.Domain == "" {
			return errors.New("missing saved preview domain")
		}
	}
	s.Previews = preview.New(ctx, addr, auth)
	s.Previews.Configure(cfg)
	return nil
}

func (s *Service) SetPreview(ctx context.Context, domain, origin string) error {
	cfg, err := preview.ParseConfig(domain, origin)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.Previews.Config()
	if old.Console != "" && old.Console != origin {
		return fmt.Errorf("%w: use the configured console", ErrInvalid)
	}
	if cfg == old {
		return nil
	}
	if err := s.q.SetPreviewSettings(ctx, sqlc.SetPreviewSettingsParams{PreviewDomain: cfg.Domain, PreviewConsole: cfg.Console}); err != nil {
		return err
	}
	s.Previews.Configure(cfg)
	return nil
}

type exposeArgs struct {
	Port     int    `json:"port"`
	Minutes  *int   `json:"minutes"`
	RunnerID string `json:"runnerId"`
	Stop     string `json:"stop"`
}

func (s *Service) AccountPreviewTools(user, botID string, cli engine.CLITools, resolve func(context.Context, engine.TaskContext, string) (*outbound.Client, error)) *engine.Extension {
	ext := &engine.Extension{Name: "previews"}
	if s.Previews == nil {
		return ext
	}
	schema := engine.ObjectSchema(nil, map[string]any{
		"port":     map[string]any{"type": "integer", "minimum": 1, "maximum": 65535},
		"minutes":  map[string]any{"type": "integer", "enum": []int{30, 60}},
		"runnerId": map[string]any{"type": "string"},
		"stop":     map[string]any{"type": "string"},
	})
	tool := engine.NewContextJSONTool("expose", "When the Owner asks to see a trusted development service, preview its loopback HTTP port on the current Runner or a specified local or outbound runnerId. Return the clickable link and its expiration time. Defaults to 30 minutes. To close it early, pass only stop with the preview ID.", schema, true, func(ctx context.Context, c engine.TaskContext, raw map[string]any) (any, error) {
		if botID != c.BotID || !s.Previews.Enabled() {
			return nil, errors.New("preview unavailable")
		}
		var a exposeArgs
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &a, json.RejectUnknownMembers(true)); err != nil {
			return nil, err
		}
		if _, ok := raw["stop"]; ok {
			if len(raw) != 1 || a.Stop == "" {
				return nil, errors.New("provide only the preview ID to stop")
			}
			if _, err := resolve(ctx, c, ""); err != nil {
				return nil, err
			}
			if err := s.Previews.StopFor(user, botID, a.Stop); err != nil {
				return nil, err
			}
			return "Preview closed.", nil
		}
		minutes := 30
		if _, ok := raw["minutes"]; ok {
			if a.Minutes == nil {
				return nil, errors.New("expected 30 or 60 minutes")
			}
			minutes = *a.Minutes
		}
		if _, ok := raw["runnerId"]; ok {
			if strings.TrimSpace(a.RunnerID) == "" {
				return nil, errors.New("expected a Runner ID")
			}
		}
		client, err := resolve(ctx, c, a.RunnerID)
		if err != nil {
			return nil, err
		}
		scope := previewScope{user: user, check: func(request context.Context) bool {
			current, err := resolve(request, c, a.RunnerID)
			return err == nil && current == client
		}}
		if client == nil {
			return s.expose(ctx, botID, runner.LocalID, a.Port, minutes, scope)
		}
		return s.Previews.OpenFor(user, botID, client, a.Port, minutes, scope.check) //nolint:contextcheck // The preview belongs to the app lifetime.
	})
	registration := cli.Expose(tool.AccountNative(botID), tool, false)
	registration.Replay = durable.ReplayUnsafe
	ext.Tools = []*durable.ToolRegistration{registration}
	return ext
}

type previewScope struct {
	user  string
	check func(context.Context) bool
}

func (s *Service) expose(ctx context.Context, botID, ref string, port, minutes int, authorization ...previewScope) (preview.Link, error) {
	res, err := s.envs.ResolveForBot(ctx, botID, ref)
	if err != nil {
		return preview.Link{}, err
	}
	if res.Kind != runner.KindLocal && res.Kind != runner.KindRunner {
		return preview.Link{}, errors.New("previews require local or an outbound Runner")
	}
	if _, err := s.envs.Stamp(ctx, botID, res.ID); err != nil {
		return preview.Link{}, err
	}
	var client *outbound.Client
	if res.Kind == runner.KindRunner {
		client, err = s.envs.Runners().Connection(ctx, res.ID)
		if err != nil {
			return preview.Link{}, err
		}
	}
	var scope previewScope
	if len(authorization) > 0 {
		scope = authorization[0]
	}
	return s.Previews.OpenFor(scope.user, botID, client, port, minutes, scope.check) //nolint:contextcheck // The preview belongs to the app and outlives this tool call.
}
