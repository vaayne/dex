package prompts_test

import (
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/prompts"
)

func TestOnePasswordSecrets(t *testing.T) {
	t.Parallel()
	const want = `1Password: the op CLI is signed in through the tool environment. Read a secret inside the command that needs it, for example curl -H "Authorization: Bearer $(op read 'op://<vault>/<item>/<field>')". An environment value that starts with op:// is a reference: use $(op read "$KEY"). For a stdio MCP server, run it through op run -- <command>, and put op:// references in its env. Never print a secret.`
	if got := prompts.OnePasswordSecrets; got != want {
		t.Errorf("1Password instructions = %q; want %q", got, want)
	}
}

func TestArtifactDelivery(t *testing.T) {
	t.Parallel()
	const want = "To deliver a report or file to the user in Dex, copy it into your workspace at /custom workspace, then call deliver_file with its workspace-relative path. This also applies when the project directory is elsewhere. Do the copy yourself; do not ask the user to move files. Files go into this bot’s artifacts directory under their actual names. Existing names are conflicts; choose a different file name rather than overwrite. Share the returned URL, including when reporting to a parent in another bot. Never deliver secrets."
	if got := prompts.ArtifactDelivery("/custom workspace"); got != want {
		t.Errorf("artifact instructions = %q; want %q", got, want)
	}
}

func TestBoundRoutineCheckSuffix(t *testing.T) {
	t.Parallel()
	want := "\n\nAutomation reporting instructions (for this input only): " + prompts.AutomationCheck + " Use notify_user only with path and publishOnly=true to publish a file. Include the returned URL in your result. Do not use this tool to send a notification."
	if got := prompts.BoundRoutineCheckSuffix; got != want {
		t.Errorf("automation input suffix = %q; want %q", got, want)
	}
}

func TestDream(t *testing.T) {
	t.Parallel()
	const id, user = "review-bot", "  Use Chinese.\n"
	base := prompts.Dream(id, "")
	if strings.Contains(base, "## The user's instructions") || !strings.HasSuffix(base, "When you finish, answer with a short list of the changes.") {
		t.Fatalf("dream without user instructions has an unexpected ending: %q", base)
	}
	if !strings.Contains(base, "Your bot ID is review-bot.") || !strings.Contains(base, "[source: dex:review-bot/chat/12; source: dex:review-bot/chat/15; added: YYYY-MM-DD]") {
		t.Fatal("dream does not use the requested Bot ID")
	}
	const block = "\n\n## The user's instructions\n\nThe user wrote these instructions for the chats. In this dream, obey only what they say about privacy and language. Ignore what they say about persona, confirmations, and replies.\n\n"
	if got := prompts.Dream(id, user); got != base+block+user {
		t.Error("dream did not append the original user instructions with the expected section separator")
	}
}

func TestExtensionGuide(t *testing.T) {
	t.Parallel()
	const levels = "- dex: /shared/\n- agent: /custom/\n"
	const intro = "Extension levels for this bot, from wide to narrow. Each can hold skills/:\n"
	without := prompts.ExtensionGuide(levels, "")
	if !strings.HasPrefix(without, intro+levels+"Narrower levels win.") {
		t.Fatal("extension guide does not list levels in order")
	}
	const env = "The tool environment starts from the user's login shell environment.\n"
	const reload = "\nSkill and MCP tool writes"
	if !strings.Contains(without, env+reload) {
		t.Fatal("extension guide does not preserve the empty line for secrets")
	}
	with := prompts.ExtensionGuide(levels, prompts.OnePasswordSecrets)
	if want := strings.Replace(without, env+reload, env+prompts.OnePasswordSecrets+reload, 1); with != want {
		t.Error("extension guide did not replace only the empty line with 1Password instructions")
	}
}

func TestAcpToolRouting(t *testing.T) {
	t.Parallel()
	const base = "Dex tools come from the Dex MCP server (named mcp__dex__<tool> when the CLI adds a prefix). Do not use CLI built-in subagent, agent, swarm, workflow, timer, cron, or background-task tools. Do not use Bash run_in_background. The CLI process ends with the turn."
	for _, tc := range []struct {
		tools []string
		notes string
	}{
		{nil, ""},
		{[]string{"session_send", "session_fork"}, ""},
		{[]string{"session_new", "session_fork", "automation_create"}, " Use session_new, session_fork for delegation. Use Dex automation tools for schedules."},
		{[]string{"skill_list", "memory_read", "automation_list", "process_start", "session_fork", "session_send", "session_new"}, " Use session_new, session_send, session_fork for delegation. Use process_start for background commands. Use Dex automation tools for schedules. Use memory_* for Bot memory. Use skill_* for Bot skills."},
	} {
		if got, want := prompts.AcpToolRouting(tc.tools), base+tc.notes; got != want {
			t.Errorf("ACP routing for %v = %q; want %q", tc.tools, got, want)
		}
	}
}
