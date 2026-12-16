package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/engine"
)

func TestUserSteersAcpTurn(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{"steer-now", "steer-held"} {
		t.Run(prompt, func(t *testing.T) {
			t.Parallel()
			// Given a CLI that inserts a prompt during its work or after it.
			d := startDex(t, t.TempDir(), "")
			registerAcpProvider(t, d)
			project := t.TempDir()
			id := d.mainSession(t)
			d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
			d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": project}, nil)
			if prompt == "steer-now" {
				writeFile(t, filepath.Join(project, "acp-capture-mcp"), "")
			}
			var release *os.File
			if prompt == "steer-now" {
				gate := filepath.Join(project, "acp-after-steer")
				if err := syscall.Mkfifo(gate, 0o600); err != nil {
					t.Fatal(err)
				}
				var err error
				release, err = os.OpenFile(gate, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer release.Close()
			}
			w := d.watch(t, id)
			d.send(t, id, prompt)
			pid := strings.TrimSpace(waitTaskFile(t, filepath.Join(project, prompt+".pid")))

			// When the user steers, the same process answers the new message.
			steer := uuid.NewV7().String()
			d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": steer, "text": "change", "mode": "steer"}, nil, http.StatusAccepted)
			w.until(t, "steered input placed", func(tr *transcript) bool {
				return slices.ContainsFunc(tr.items, func(it item) bool { return it.ID == steer && it.EntryID != 0 })
			})
			entry := w.tr.items[slices.IndexFunc(w.tr.items, func(it item) bool { return it.ID == steer && it.EntryID != 0 })].EntryID
			if release != nil {
				// The same CLI grant now records writes against the inserted input.
				client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
				requireAcpToolText(t, client, "task_new", map[string]any{"title": "Task after steer"})
				var source string
				if err := sessionDB(t, d).QueryRowContext(t.Context(), `SELECT source_request_id FROM operations WHERE action = 'new'`).Scan(&source); err != nil || source != steer {
					t.Fatalf("tool source = %q, %v; want %q", source, err, steer)
				}
				if _, err := fmt.Fprintln(release, "release"); err != nil {
					t.Fatal(err)
				}
			}
			w.until(t, "steered answer", answered("new: steered "+pid+" change"))
			d.waitSettled(t, id)
			if b := readAcpBinding(t, d, id); b.SeenInput != entry {
				t.Fatalf("input anchor = %d; want %d", b.SeenInput, entry)
			}

			// Then the message comes after the first part, and the next turn has no repeated context.
			var order []string
			for _, it := range w.tr.items {
				order = append(order, it.Kind+":"+it.Text+it.Status)
			}
			if want := []string{"user:" + prompt, "tool:done", "assistant:Working.", "user:change", "assistant:new: steered " + pid + " change"}; !slices.Equal(order, want) {
				t.Fatalf("transcript: %q; want %q", order, want)
			}
			d.send(t, id, "next")
			w.until(t, "next turn", answered("loaded: next"))
			if log := awaitAcpInputs(t, project, 3); len(log) != 3 {
				t.Fatalf("unexpected prompts: %+v", log)
			}
		})
	}
}

func TestUserSteerRunsOnceWhenAcpDoesNotInsertIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		prompt string
		sent   int
	}{{"steer-reject", 3}, {"steer-lost", 2}} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()
			// Given a steered message that the CLI has read but not inserted.
			d := startDex(t, t.TempDir(), "")
			registerAcpProvider(t, d)
			project := t.TempDir()
			gate := filepath.Join(project, "acp-release")
			if err := syscall.Mkfifo(gate, 0o600); err != nil {
				t.Fatal(err)
			}
			release, err := os.OpenFile(gate, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer release.Close()
			id := newMachineACPSession(t, d, "", project)
			w := d.watch(t, id)
			d.send(t, id, tc.prompt)
			waitTaskFile(t, filepath.Join(project, tc.prompt+".pid"))
			steer := uuid.NewV7().String()
			d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": steer, "text": "change", "mode": "steer"}, nil, http.StatusAccepted)
			awaitAcpInputs(t, project, 2)

			// The user cannot withdraw a message that the CLI can already have.
			d.must(t, http.MethodPost, withdrawPath(id, steer), nil, nil, http.StatusConflict)

			// When the CLI rejects the message, it runs as its own turn. When the CLI exits, Dex does not resend it.
			if _, err := fmt.Fprintln(release, "release"); err != nil {
				t.Fatal(err)
			}
			if tc.prompt == "steer-reject" {
				w.until(t, "separate turn", answered("loaded: change"))
			} else {
				waitACPFailure(t, d, steer, engine.AcpUnknownOutcome)
			}
			if log := awaitAcpInputs(t, project, tc.sent); len(log) != tc.sent {
				t.Fatalf("unexpected prompts: %+v", log)
			}
		})
	}
}

func TestUserQueuesAcpSteerWhenTheTurnCannotAcceptIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, update, text string
	}{
		{"mode", `{"sessionUpdate":"current_mode_update","currentModeId":"auto"}`, "follow-up"},
		{"model", `{"sessionUpdate":"config_option_update","configOptions":[{"configId":"model","type":"select","currentValue":"model-b","options":[{"value":"model-b"}]}]}`, "follow-up"},
		{"v1", "", "follow-up"},
		{"slash input", "", "/follow-up"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			base := acpSessionCLI
			finish := `update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'`
			if tc.name == "v1" {
				base = acpV1Fixture()
				finish = `printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next"`
			}
			base = strings.Replace(base, `      case "$text" in
        stream)`, `      text=${text##*'\n[User Message]\n'}
      case "$text" in
        stream)`, 1)
			fixture := strings.Replace(base, `        stream)`, `        config-change)
          if [ -n '`+tc.update+`' ]; then update '`+tc.update+`'; fi
          update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"Changed configuration."}}'
          read -r release < acp-release
          `+finish+`
          continue ;;
        stream)`, 1)
			registerAcpFixtureCLI(t, d, "config-cli", fixture)
			project := t.TempDir()
			release := holdAcpMCP(t, project)
			if err := os.Remove(filepath.Join(project, "acp-capture-mcp")); err != nil {
				t.Fatal(err)
			}
			id := newMachineACPSession(t, d, "", project)
			w := d.watch(t, id)
			d.send(t, id, "config-change")
			w.until(t, "CLI configuration changed", func(tr *transcript) bool {
				return tr.running && lastItem(tr).Text == "Changed configuration."
			})
			d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": uuid.NewV7().String(), "text": tc.text, "mode": "steer"}, nil, http.StatusAccepted)
			if _, err := fmt.Fprintln(release, "release"); err != nil {
				t.Fatal(err)
			}
			w.until(t, "follow-up runs in a separate turn", answered("loaded: "+tc.text))
		})
	}
}
