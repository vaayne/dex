package acpproc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CLI describes a known ACP CLI and its executable, if present.
type CLI struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Command  string `json:"command"`
	Path     string `json:"path,omitempty"`
	Detected bool   `json:"detected"`
}

var presets = []struct {
	CLI
	alternate string
	args      string
}{
	{ID: "agy", Name: "Antigravity", Command: "agy", args: "acp --disable-telemetry --cli_log_file " + os.DevNull},
	{ID: "claude-code", Name: "Claude Code", Command: "claude-agent-acp", alternate: "claude-code-acp"},
	{ID: "codex", Name: "Codex", Command: "codex-acp"},
	{ID: "gemini", Name: "Gemini CLI", Command: "gemini", args: "--acp"},
	// PiG reserves "opencode" for the OpenCode Zen HTTP provider.
	{ID: "opencode-acp", Name: "OpenCode", Command: "opencode", args: "acp"},
	{ID: "copilot-acp", Name: "GitHub Copilot", Command: "copilot", args: "--acp"},
	{ID: "cursor-agent-acp", Name: "Cursor", Command: "cursor-agent", args: "acp"},
	{ID: "qwen-acp", Name: "Qwen Code", Command: "qwen", args: "--acp"},
	{ID: "kimi-acp", Name: "Kimi CLI", Command: "kimi", args: "acp"},
	{ID: "auggie-acp", Name: "Auggie", Command: "auggie", args: "--acp"},
	{ID: "cline-acp", Name: "Cline", Command: "cline", args: "--acp"},
	{ID: "droid-acp", Name: "Droid", Command: "droid", args: "exec --output-format acp-daemon"},
	{ID: "kilo-acp", Name: "Kilo", Command: "kilo", args: "acp"},
	{ID: "amp-acp", Name: "Amp", Command: "amp-acp"},
	{ID: "pi-acp", Name: "Pi", Command: "pi-acp"},
	{ID: "vibe-acp", Name: "Mistral Vibe", Command: "vibe-acp"},
}

// Args returns the arguments for a CLI process. An empty override uses the preset.
func Args(program, override string) []string {
	if args := strings.Fields(override); len(args) != 0 {
		return args
	}
	base := filepath.Base(program)
	for _, preset := range presets {
		if base == preset.Command || preset.alternate != "" && base == preset.alternate {
			return strings.Fields(preset.args)
		}
	}
	if strings.HasSuffix(base, "-acp") {
		return nil
	}
	return []string{"acp"}
}

// LegacyArgsMatch checks the default arguments of agents without spawn-args.
func LegacyArgsMatch(program string, args []string) bool {
	switch filepath.Base(program) {
	case "agy":
		return slices.Equal(args, []string{"acp", "--disable-telemetry", "--cli_log_file", os.DevNull})
	case "claude-code-acp", "claude-agent-acp", "codex-acp":
		return len(args) == 0
	case "gemini":
		return slices.Equal(args, []string{"--acp"})
	default:
		return slices.Equal(args, []string{"acp"})
	}
}

// DetectCLIs checks the executable search directories without starting a CLI.
func DetectCLIs(dirs []string) []CLI {
	clis := make([]CLI, 0, len(presets))
	for _, preset := range presets {
		cli := preset.CLI
		program, err := FindProgram(cli.Command, dirs)
		if err != nil && preset.alternate != "" {
			if program, err = FindProgram(preset.alternate, dirs); err == nil {
				cli.Command = preset.alternate
			}
		}
		if err == nil {
			cli.Path, cli.Detected = program, true
		}
		clis = append(clis, cli)
	}
	slices.SortStableFunc(clis, func(a, b CLI) int {
		if a.Detected == b.Detected {
			return 0
		}
		if a.Detected {
			return -1
		}
		return 1
	})
	return clis
}
