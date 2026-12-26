//go:build darwin && !ios

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/apps/native/internal/inapp"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/internal/api"
)

const labPrefix = "io.recally.dex.lab."

var labMode string // Set only by the macOS lab task.

func init() {
	if labMode != "" || strings.HasPrefix(core.App().ID, labPrefix) {
		launchLab = func() {
			if err := runLab(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}
}

// Each bundle is bound to a fresh, private root. Never resume an old workspace.
func claimLab(parent, root, id, mode, exe string, getenv func(string) string) error {
	invalid := errors.New("invalid Dex lab identity or workspace")
	suffix, ok := strings.CutPrefix(filepath.Base(root), "dex-lab-")
	if !ok || suffix == "" || filepath.Dir(root) != parent || mode != "native" && mode != "control" || id != labPrefix+mode+"."+suffix {
		return invalid
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil || canonical != root || exe != filepath.Join(root, "Dex.app/Contents/MacOS/Dex") {
		return invalid
	}
	base, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer base.Close()
	dir, err := base.OpenRoot(filepath.Base(root))
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil || info.Mode().Perm() != 0700 {
		return invalid
	}
	for key, sub := range map[string]string{
		"HOME": "home", "CFFIXED_USER_HOME": "home", "DEX_DATA_DIR": "data",
		"TMPDIR": "tmp", "XDG_CACHE_HOME": "cache", "CODEX_HOME": "home/.codex",
		"CLAUDE_CONFIG_DIR": "home/.claude", "PI_CODING_AGENT_DIR": "home/.pi/agent",
	} {
		if getenv(key) != filepath.Join(root, sub) {
			return invalid
		}
	}
	// The launcher creates the marker. A second launch cannot claim it again.
	if err := dir.Remove("ready-" + id); err != nil {
		return fmt.Errorf("claim lab: %w", err)
	}
	for _, sub := range []string{"data", "home", "tmp", "cache"} {
		if err := dir.Mkdir(sub, 0700); err != nil {
			return err
		}
	}
	return nil
}

func runLab() (err error) {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if len(os.Args) != 2 || os.Args[1] != "--probe" && os.Args[1] != "--window" {
		return errors.New("select --window or --probe")
	}
	root := os.Getenv("DEX_LAB_ROOT")
	if err := claimLab("/private/tmp", root, core.App().ID, labMode, exe, os.Getenv); err != nil {
		return err
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, err := inapp.Start(ctx, inapp.Config{DataDir: os.Getenv("DEX_DATA_DIR"), LabHome: os.Getenv("HOME"), Version: core.App().Version})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rt.Close()) }()
	handler := rt.Handler()
	if os.Args[1] == "--probe" {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != bridge.LocalHost {
				http.Error(w, "unexpected workspace", http.StatusForbidden)
				return
			}
			fmt.Println("in-process", r.Method, r.Host, r.URL.Path)
			rt.Handler().ServeHTTP(w, r)
		})
	}
	client := &workspaceClient{origin: localWorkspaceTarget, local: handler}
	if err := seedLab(ctx, client); err != nil {
		return err
	}
	if os.Args[1] == "--probe" {
		return probeLab(ctx, client)
	}
	opts := []nsgo.Option{nsgo.WindowSize(1120, 760), nsgo.WindowConstraints(mainWindowConstraints), nsgo.WindowTitleBar(core.TitleBarHidden, macTitleBarHeight)}
	nsgo.Run(func(cx *core.Scope) core.Node {
		if labMode == "control" {
			return labControl(cx, client)
		}
		return labView(cx, client, root)
	}, append(opts, webview.Options()...)...)
	return nil
}

func seedLab(ctx context.Context, c *workspaceClient) error {
	if err := c.doJSON(ctx, http.MethodPut, botPath("default"), map[string]string{"name": "Studio", "provider": "faux", "modelId": "echo"}, nil); err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, "/api/bots", api.CreateBotInput{Name: "Research"}, nil)
}

func probeLab(ctx context.Context, c *workspaceClient) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	main, err := c.GetMainSession(ctx, "default")
	if err != nil {
		return err
	}
	start := time.Now()
	if err := c.SendMessage(ctx, "default", main.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "lab probe"}); err != nil {
		return err
	}
	var state transcriptState
	found := false
	err = c.readTranscript(ctx, sessionPath("default", main.Id), func(e transcriptEvent) {
		state.apply(e)
		if !state.running {
			for _, item := range state.live {
				if item.Kind == "assistant" && item.Text == "echo: lab probe" {
					found = true
					cancel()
				}
			}
		}
	})
	if !found {
		return fmt.Errorf("no lab reply: %w", err)
	}
	fmt.Printf("%s local faux/echo completed in %v\n", core.App().ID, time.Since(start))
	return nil
}
