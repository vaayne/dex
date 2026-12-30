package app_test

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUserUpgradesDefaultBot(t *testing.T) {
	dir := t.TempDir()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "control.sqlite")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS("../db/migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(t.Context(), 20261230050000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('default','Default','faux','tool',1)`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	// Given a pre-upgrade Bot and valid inputs for all four media operations.
	var pixel bytes.Buffer
	if err := png.Encode(&pixel, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		t.Log("provider", r.URL.Path)
		switch r.URL.Path {
		case "/decisions":
			fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
		case "/images/generations", "/images/edits":
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"total_tokens":3}}`, base64.StdEncoding.EncodeToString(pixel.Bytes()))
		case "/audio/transcriptions":
			fmt.Fprint(w, `{"text":"hello"}`)
		case "/audio/speech":
			fmt.Fprint(w, wav)
		default:
			t.Error("unexpected route", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	d := startDex(t, dir, "")
	d.must(t, "PUT", "/api/settings/providers/desk", map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": srv.URL, "apiKey": "local"}, nil)
	imageID := d.mustUpload(t, "sample.png", pixel.Bytes()).ID
	audioID := d.mustUpload(t, "sample.wav", []byte(wav)).ID
	cases := []struct{ slot, model, msg, want string }{
		{"decision", "gpt-6-luna", `decide {"state":{"ticket":"charge"},"questions":{"billing":{"type":"bool","instructions":"Billing?","criteria":{"true":"Payment","false":"Other"}}}}`, "0.93"},
		{"image", "gpt-image-2", `image_generate {"text":"paint"}`, "tool: "},
		{"image", "gpt-image-2", `image_edit {"text":"paint","uploadId":"` + imageID + `"}`, "tool: "},
		{"transcription", "gpt-4o-mini-transcribe", `audio_transcribe {"uploadId":"` + audioID + `"}`, "hello"},
		{"synthesis", "gpt-4o-mini-tts", `audio_synthesize {"text":"hello","voice":"alloy"}`, "tool: "},
	}
	// When the owner enables all global defaults, an upgrade must not opt in.
	last := ""
	for _, c := range cases {
		if c.slot != last {
			d.must(t, "PUT", "/api/settings/tool-models", map[string]string{"slot": c.slot, "provider": "desk", "modelId": c.model}, nil, 204)
			last = c.slot
		}
	}
	for _, c := range cases {
		id := d.newSessionWithMessage(t, c.msg)
		d.watch(t, id).until(t, "blocked "+c.slot, answeredWith("tool error:"))
		d.waitSettled(t, id)
		if calls.Load() != 0 {
			t.Fatal("unexpected legacy grant", c.slot, calls.Load())
		}
		t.Log("before opt-in", c.slot, calls.Load())
	}
	// Then explicit inheritance permits exactly one request per operation.
	last = ""
	for _, c := range cases {
		if c.slot != last {
			d.must(t, "PUT", "/api/bots/default/tool-models", map[string]any{"slot": c.slot, "provider": "", "modelId": "", "inherit": true}, nil, 204)
			last = c.slot
		}
	}
	d.applied(t)
	for _, c := range cases {
		before := calls.Load()
		id := d.newSessionWithMessage(t, c.msg)
		d.watch(t, id).until(t, "opt-in "+c.slot, answeredWith(c.want))
		d.waitSettled(t, id)
		if calls.Load() != before+1 {
			t.Fatal("unexpected requests", c.slot, calls.Load()-before)
		}
	}
	// A Bot created after the upgrade follows Global without an opt-in.
	var fresh apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Fresh", "provider": "faux", "modelId": "tool"}, &fresh, 201)
	var session sessionInfo
	d.must(t, "POST", "/api/bots/"+fresh.ID+"/sessions", nil, &session, 201)
	b := botSession{bots: &bots{d: d, t: t}, bot: fresh.ID, id: session.ID}
	before := calls.Load()
	b.send(`image_generate {"text":"new bot"}`)
	b.watch().until(t, "new Bot inherits image", answeredWith("tool: "))
	if calls.Load() != before+1 {
		t.Fatal("new Bot did not inherit", calls.Load()-before)
	}
}
