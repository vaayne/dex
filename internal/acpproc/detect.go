package acpproc

import "slices"

// CLI describes a known ACP CLI and its executable, if present.
type CLI struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Command  string `json:"command"`
	Path     string `json:"path,omitempty"`
	Detected bool   `json:"detected"`
}

var knownCLIs = []CLI{
	{ID: "agy", Name: "Antigravity", Command: "agy"},
	{ID: "claude-code", Name: "Claude Code", Command: "claude-agent-acp"},
	{ID: "codex", Name: "Codex", Command: "codex-acp"},
	{ID: "gemini", Name: "Gemini CLI", Command: "gemini"},
	// PiG reserves "opencode" for the OpenCode Zen HTTP provider.
	{ID: "opencode-acp", Name: "OpenCode", Command: "opencode"},
}

// DetectCLIs checks the executable search directories without starting a CLI.
func DetectCLIs(dirs []string) []CLI {
	clis := slices.Clone(knownCLIs)
	for i, cli := range clis {
		program, err := FindProgram(cli.Command, dirs)
		if err != nil && cli.Command == "claude-agent-acp" {
			if program, err = FindProgram("claude-code-acp", dirs); err == nil {
				clis[i].Command = "claude-code-acp"
			}
		}
		if err == nil {
			clis[i].Path, clis[i].Detected = program, true
		}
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
