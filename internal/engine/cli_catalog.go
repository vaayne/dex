package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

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

// withCLIProbe runs probe with a short-lived CLI binding in a temporary directory
// on the provider's Runner. task names the work in the timeout message.
func (c *Catalog) withCLIProbe(ctx context.Context, settings ProviderSettings, task string, probe func(context.Context, cliLauncher, CLIBinding, bool) error) error {
	const limit = 30 * time.Second
	timeout := func(host string) error {
		return fmt.Errorf("%s %s timed out after %d seconds; check the CLI and its login on %s", strings.ToUpper(settings.API), task, int(limit.Seconds()), host)
	}
	if settings.remoteCLI() {
		launcher, err := c.remoteCLILauncher(ctx, settings.RunnerID)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeoutCause(ctx, limit, timeout("the Runner"))
		defer cancel()
		cwd, cleanup, err := cliTempDir(ctx, launcher, "dex-cli-probe-")
		if err != nil {
			return err
		}
		defer cleanup()
		cwd, err = launcher.directory(ctx, cwd)
		if err != nil {
			return remoteCLIPathError(err, "The CLI probe directory is unavailable on the Runner.")
		}
		return probe(ctx, launcher, CLIBinding{Command: settings.Command, Runtime: settings.Args, Cwd: cwd, remote: launcher}, true)
	}

	path := c.localCLIPath(ctx)
	program, env, err := cliproc.ResolveProgram(settings.Command, path, os.LookupEnv)
	if err != nil {
		return &privateError{message: "CLI executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}
	cwd, err := os.MkdirTemp("", "dex-cli-probe-*")
	if err != nil {
		return &privateError{message: "cannot create a CLI probe directory", cause: err}
	}
	defer os.RemoveAll(cwd)

	ctx, cancel := context.WithTimeoutCause(ctx, limit, timeout("the host"))
	defer cancel()
	return probe(ctx, localCLILauncher{program: program, env: env, probe: true}, CLIBinding{Command: settings.Command, Runtime: settings.Args, Cwd: cwd}, false)
}
