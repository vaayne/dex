package acpproc

import (
	"os"
	"slices"
)

// CLI describes a known ACP CLI and its executable, if present.
type CLI struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Command  string `json:"command"`
	Args     string `json:"args,omitempty"`
	Path     string `json:"path,omitempty"`
	Detected bool   `json:"detected"`
}

var presets = []struct {
	CLI
	alternate string
}{
	{ID: "agy", Name: "Antigravity", Command: "agy", Args: "acp --disable-telemetry --cli_log_file " + os.DevNull},
	{ID: "claude-code", Name: "Claude Code", Command: "claude-agent-acp", alternate: "claude-code-acp"},
	{ID: "codex", Name: "Codex", Command: "codex-acp"},
	{ID: "gemini", Name: "Gemini CLI", Command: "gemini", Args: "--acp"},
	// PiG reserves "opencode" for the OpenCode Zen HTTP provider.
	{ID: "opencode-acp", Name: "OpenCode", Command: "opencode", Args: "acp"},
	{ID: "copilot-acp", Name: "GitHub Copilot", Command: "copilot", Args: "--acp"},
	{ID: "cursor-agent-acp", Name: "Cursor", Command: "cursor-agent", Args: "acp"},
	{ID: "qwen-acp", Name: "Qwen Code", Command: "qwen", Args: "--acp"},
	{ID: "kimi-acp", Name: "Kimi CLI", Command: "kimi", Args: "acp"},
	{ID: "auggie-acp", Name: "Auggie", Command: "auggie", Args: "--acp"},
	{ID: "cline-acp", Name: "Cline", Command: "cline", Args: "--acp"},
	{ID: "droid-acp", Name: "Droid", Command: "droid", Args: "exec --output-format acp-daemon"},
	{ID: "kilo-acp", Name: "Kilo", Command: "kilo", Args: "acp"},
	{ID: "amp-acp", Name: "Amp", Command: "amp-acp"},
	{ID: "pi-acp", Name: "Pi", Command: "pi-acp"},
	{ID: "vibe-acp", Name: "Mistral Vibe", Command: "vibe-acp"},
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
