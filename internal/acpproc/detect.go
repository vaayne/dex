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
