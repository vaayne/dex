//go:build darwin && !ios

package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/upload"
)

type labTarget struct {
	root, bot string
	id        int64
}

type labRow struct {
	labTarget
	source, title    string
	readOnly, unsent bool
}

func (row labRow) key() string { return row.source + sessionPath(row.bot, row.id) }

func labSession(root, source string, s api.Session) labRow {
	owner := source
	if s.BotId != nil {
		owner = *s.BotId
	}
	title := cmp.Or(s.Title, "New session")
	if s.Main {
		title = "Main"
	}
	return labRow{labTarget: labTarget{root, owner, s.Id}, source: source, title: title, readOnly: s.ReadOnly != nil && *s.ReadOnly}
}

type labIndex struct {
	bots []api.Bot
	rows []labRow
}

func labSessions(ctx context.Context, c *workspaceClient, root string) (labIndex, error) {
	bots, err := c.ListBots(ctx)
	if err != nil {
		return labIndex{}, err
	}
	index := labIndex{bots: bots}
	for _, bot := range bots {
		main, err := c.GetMainSession(ctx, bot.ID)
		if err != nil {
			return labIndex{}, err
		}
		index.rows = append(index.rows, labSession(root, bot.ID, main))
		var list api.SessionList
		if err := c.doJSON(ctx, http.MethodGet, botPath(bot.ID)+"/sessions", nil, &list); err != nil {
			return labIndex{}, err
		}
		for _, session := range list.Sessions {
			index.rows = append(index.rows, labSession(root, bot.ID, session))
		}
	}
	return index, nil
}

type labDraft struct {
	text, problem string
	files         []api.Attachment
	pending       api.MessageInput
	revision      uint64
	busy          bool
}

func (d *labDraft) message() api.MessageInput {
	ids := make([]string, 0, len(d.files))
	for _, file := range d.files {
		ids = append(ids, file.ID)
	}
	var previous []string
	if d.pending.Attachments != nil {
		previous = *d.pending.Attachments
	}
	if d.pending.Id == "" || d.pending.Text != d.text || !slices.Equal(ids, previous) {
		d.pending = api.MessageInput{Id: uuid.NewV7().String(), Text: d.text}
		if len(ids) > 0 {
			d.pending.Attachments = &ids
		}
	}
	return d.pending
}

func (d *labDraft) settle(id string, revision uint64, err error) {
	if d.pending.Id != id {
		return
	}
	d.busy = false
	if err != nil {
		d.problem = "Could not send. Try again."
		return
	}
	if sent := d.pending.Attachments; sent != nil {
		d.files = slices.DeleteFunc(d.files, func(file api.Attachment) bool {
			return slices.Contains(*sent, file.ID)
		})
	}
	d.pending = api.MessageInput{}
	if d.revision == revision {
		d.text = ""
	}
}

// Only synthetic files in the disposable workspace can enter a lab prompt.
func (target labTarget) upload(ctx context.Context, c *workspaceClient, uri string) (api.Attachment, error) {
	var result api.Attachment
	file, err := core.FileFromURL(uri)
	if err != nil {
		return result, err
	}
	rel, err := filepath.Rel(target.root, file.Path)
	if err != nil || !filepath.IsLocal(rel) {
		return result, errors.New("drop a file from the lab directory")
	}
	f, err := os.OpenInRoot(target.root, rel)
	if err != nil {
		return result, err
	}
	defer f.Close()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", file.Name)
	if err != nil {
		return result, err
	}
	n, err := io.Copy(part, io.LimitReader(f, upload.MaxSize+1))
	if err != nil {
		return result, err
	}
	if n > upload.MaxSize {
		return result, upload.ErrTooLarge
	}
	if err := writer.Close(); err != nil {
		return result, err
	}
	err = c.readJSON(ctx, http.MethodPost, botPath(target.bot)+"/uploads", writer.FormDataContentType(), &buf, &result)
	return result, err
}

const labTranscriptPath = "/__lab/transcript"

func labResources(handler http.Handler) http.Handler {
	mux := http.NewServeMux()
	for _, path := range []string{
		labTranscriptPath, "/assets/",
		"/api/bots/{bot}/uploads/{id}",
		"/api/bots/{bot}/sessions/{session}/items/{id}",
		"/api/artifacts/{id}/versions",
		"/api/artifacts/{id}/versions/{version}",
	} {
		mux.Handle("GET "+path, handler)
	}
	return mux
}

type labReader struct {
	ctx        context.Context
	cx         *core.Scope
	client     *workspaceClient
	pane       *webview.HostController
	generation uint64
	target     labTarget
	cancel     context.CancelFunc
	state      transcriptState
	ready      bool
	status     *core.Signal[string]
}

func (r *labReader) publish() {
	if r.ready && r.target.id != 0 {
		r.pane.Send("dex-native-transcript", struct {
			Generation uint64        `json:"generation"`
			Bot        string        `json:"botId"`
			Session    int64         `json:"sessionId"`
			Items      []engine.Item `json:"items"`
			Running    bool          `json:"running"`
		}{r.generation, r.target.bot, r.target.id, r.state.live, r.state.running})
	}
}

func (r *labReader) selectTarget(target labTarget) {
	if r.cancel != nil {
		r.cancel()
	}
	r.generation++
	generation := r.generation
	r.target = target
	r.state = transcriptState{}
	r.status.Set("Connecting…")
	r.publish()
	ctx, cancel := context.WithCancel(r.ctx)
	r.cancel = cancel
	go func() {
		for ctx.Err() == nil {
			err := r.client.readTranscript(ctx, sessionPath(target.bot, target.id), func(event transcriptEvent) {
				r.cx.Post(func() {
					if r.generation != generation {
						return
					}
					r.state.apply(event)
					if r.state.running {
						r.status.Set("Working")
					} else {
						r.status.Set("Ready")
					}
					r.publish()
				})
			})
			if ctx.Err() != nil {
				return
			}
			r.cx.Post(func() {
				if r.generation == generation {
					r.status.Set(fmt.Sprintf("Reconnecting… %v", err))
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

func labControl(cx *core.Scope, c *workspaceClient) core.Node {
	host := new(webview.HostController)
	host.OnReset = func() { host.SetReady(false) }
	host.OnMessage = func(raw string) {
		if labReady(raw) {
			host.SetReady(true)
			host.Send("dex-native-geometry", workspaceGeometry(cx, true, host.HTMLPreview))
		}
	}
	labMenu(cx, func() { host.Send("dex-native-command", "search") }, func() { host.Send("dex-native-command", "new-session") }, func() { host.Send("dex-native-command", "settings") })
	return webview.View(cx, webview.Config{Origin: localWorkspaceTarget, InitialPath: "/", Ephemeral: true}, c.local, func() { cx.ShowAlert(core.AlertConfig{Title: "Cannot load the lab"}, nil) }, func() {}, host)
}

func labReady(raw string) bool {
	var msg hostMessage
	return json.Unmarshal([]byte(raw), &msg) == nil && msg.Op == "ready" && !msg.Embedded
}
