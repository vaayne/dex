package engine

import (
	"cmp"
	"context"
	"os"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/cliproc"
)

func (c *Catalog) localCLIPath(ctx context.Context) []string {
	if c.hostEnv != nil {
		c.hostEnv.load(ctx)
	}
	return c.cliPath("")
}

func (c *Catalog) cliPath(cwd string) []string {
	base := os.Getenv("PATH")
	var login string
	if c.hostEnv != nil {
		base = cmp.Or(c.hostEnv.fallback["PATH"], base)
		if path := c.hostEnv.loginPath.Load(); path != nil {
			login = *path
		}
	}
	if login == "" || login == base {
		return cliproc.ExecutablePath(base, cwd)
	}
	return append(cliproc.ExecutablePath(login, cwd), cliproc.ExecutablePath(base, cwd)...)
}

func IsCLIAPI(api string) bool { return api == "oar" }

func (c *Catalog) IsCLI(providerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	return p != nil && IsCLIAPI(p.settings.API)
}

func streamCLI(_ context.Context, model *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	return rejectCLIRequest(model), nil
}
