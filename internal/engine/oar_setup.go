package engine

import (
	"context"
	"net/url"
	"regexp"
)

// OARRuntime describes one CLI runtime on the selected Runner.
type OARRuntime struct {
	ID, Installation, Version, Command, Status string
}

// OAREvent contains a browser action or a handoff to the Runner's terminal.
type OAREvent struct {
	Kind, URL, Code string
}

var oarRuntimeID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var oarDeviceCode = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 -]{0,63}$`)

func validOARRuntimeID(id string) bool { return id != "all" && oarRuntimeID.MatchString(id) }

// OARRuntimes probes installation and best-effort login status on the selected Runner.
func (c *Catalog) OARRuntimes(ctx context.Context, runnerID string) ([]OARRuntime, error) {
	return c.dexOARRuntimes(ctx, runnerID)
}

// SetupOAR runs runtime install or sign-in through dex-oar on the selected Runner.
func (c *Catalog) SetupOAR(ctx context.Context, runnerID, action, runtimeID, line string, emit func(OAREvent) error) error {
	return c.setupDexOAR(ctx, runnerID, action, runtimeID, line, emit)
}

func validOARAuthURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil
}
