package app_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUserUsesGlobalMedia(t *testing.T) {
	d := startDex(t, t.TempDir(), "")
	var pixel bytes.Buffer
	if err := png.Encode(&pixel, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"
	var calls, decisions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/decisions" {
			decisions.Add(1)
			fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
			return
		}
		calls.Add(1)
		t.Log(r.URL.Path)
		switch r.URL.Path {
		case "/images/generations", "/images/edits":
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"total_tokens":3}}`, base64.StdEncoding.EncodeToString(pixel.Bytes()))
		case "/audio/transcriptions":
			fmt.Fprint(w, `{"text":"hello"}`)
		case "/audio/speech":
			fmt.Fprint(w, wav)
		default:
			t.Error("unexpected endpoint")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	d.must(t, "PUT", "/api/settings/providers/desk", map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": server.URL, "apiKey": "local"}, nil)
	d.setModel(t, "tool")
	var other apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Other", "provider": "faux", "modelId": "tool"}, &other, 201)
	global := "/api/settings/tool-models"
	local := "/api/bots/default/tool-models"
	set := func(path, slot, model string) {
		t.Helper()
		p := "desk"
		if model == "" {
			p = ""
		}
		d.must(t, "PUT", path, map[string]string{"slot": slot, "provider": p, "modelId": model}, nil, 204)
	}
	blocked := func(bot string) {
		t.Helper()
		var c sessionInfo
		d.must(t, "POST", "/api/bots/"+bot+"/sessions", nil, &c, 201)
		b := botSession{bots: &bots{d: d, t: t}, bot: bot, id: c.ID}
		b.send(`image_generate {"text":"paint"}`)
		b.watch().until(t, "hidden media", answeredWith("tool error:"))
		if calls.Load() != 0 {
			t.Fatal("disabled Bot made request", calls.Load())
		}
	}
	blocked("default")
	set("/api/bots/"+other.ID+"/tool-models", "image", "")
	set(global, "image", "gpt-image-2")
	set(local, "transcription", "gpt-4o-mini-transcribe")
	set(local, "synthesis", "gpt-4o-mini-tts")
	d.applied(t)
	blocked(other.ID)
	wavID := d.mustUpload(t, "sample.wav", []byte(wav)).ID
	id := d.newSessionWithMessage(t, `audio_transcribe {"uploadId":"`+wavID+`"}`)
	d.watch(t, id).until(t, "native transcription", answeredWith("hello"))
	d.waitSettled(t, id)
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	cliID := newMachineCLISession(t, d, "", project)
	turn := d.send(t, cliID, "media")
	client := connectCLIMCP(t, awaitCLIMCP(t, project))
	args := map[string]any{"text": "paint"}
	img := requireCLIToolText(t, client, "image_generate", args)
	requireCLIToolText(t, client, "image_edit", map[string]any{"uploadId": img, "text": "edit"})
	audio := requireCLIToolText(t, client, "audio_synthesize", map[string]any{"text": "hello", "voice": "alloy"})
	if got := requireCLIToolText(t, client, "audio_transcribe", map[string]any{"uploadId": audio}); got != "hello" {
		t.Fatal(got)
	}
	if calls.Load() != 5 {
		t.Fatal(calls.Load())
	}
	if !callCLITool(t, client, "image_generate", map[string]any{"text": "paint", "provider": "other"}).IsError {
		t.Fatal("forged provider")
	}
	code := map[string]any{"code": `return await tools.image_generate({text:"paint"})`}
	result := callCLIMeta(t, client, "codemode", code)
	if result.IsError || calls.Load() != 6 {
		t.Fatal(cliMCPText(t, result), calls.Load())
	}
	set(global, "image", "")
	if !callCLITool(t, client, "image_generate", args).IsError {
		t.Fatal("revoked")
	}
	result = callCLIMeta(t, client, "tool_search", map[string]any{"query": "image_generate", "limit": 1})
	if strings.HasPrefix(cliMCPText(t, result), "image_generate\n") {
		t.Fatal("still visible")
	}
	callCLIMeta(t, client, "codemode", code)
	set(global, "image", "gpt-image-2")
	if !callCLITool(t, client, "image_generate", args).IsError || calls.Load() != 6 {
		t.Fatal("stale grant", calls.Load())
	}
	finishCLIMCP(t, release, d, turn)
	var switched atomic.Int32
	replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		switched.Add(1)
		if r.URL.Path != "/images/generations" || r.Header.Get("Authorization") != "Bearer second" {
			t.Error("wrong endpoint or credentials")
		}
		fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"total_tokens":3}}`, base64.StdEncoding.EncodeToString(pixel.Bytes()))
	}))
	defer replacement.Close()
	d.must(t, "PUT", "/api/settings/providers/second", map[string]string{"directoryId": "openai", "name": "second", "api": "openai-responses", "baseUrl": replacement.URL, "apiKey": "second"}, nil)
	d.must(t, "PUT", local, map[string]string{"slot": "image", "provider": "second", "modelId": "gpt-image-2"}, nil, 204)
	d.applied(t)
	next := d.newSessionWithMessage(t, `image_generate {"text":"switch"}`)
	d.watch(t, next).until(t, "new instance", answeredWith("tool: "))
	d.waitSettled(t, next)
	if switched.Load() != 1 || calls.Load() != 6 {
		t.Fatal("wrong routing", switched.Load(), calls.Load())
	}
	d.must(t, "DELETE", "/api/settings/providers/second", nil, nil)
	next = d.newSessionWithMessage(t, `image_generate {"text":"deleted"}`)
	d.watch(t, next).until(t, "removed override", answeredWith("tool error:"))
	if switched.Load() != 1 || calls.Load() != 6 {
		t.Fatal("fell back after removal")
	}
	set(global, "decision", "gpt-6-luna")
	d.must(t, "PUT", local, map[string]any{"slot": "image", "provider": "", "modelId": "", "inherit": true}, nil, 204)
	d.applied(t)
	codeText := `const d=await models.classify({provider:"desk",id:"gpt-6-luna"},{state:{ticket:"charge"},questions:{billing:{type:"bool",instructions:"Billing?",criteria:{true:"Payment",false:"Other"}}}});const i=await models.generateImages({provider:"desk",id:"gpt-image-2"},{input:[{type:"text",text:"paint"}]});return d.answers.billing.probability===0.93 && i.output[0].data.length>0 ? "joint-ok" : "bad";`
	next = d.newSessionWithMessage(t, "codemode "+childJSON(t, map[string]any{"code": codeText}))
	d.watch(t, next).until(t, "native models", answeredWith("joint-ok"))
	d.waitSettled(t, next)
	if switched.Load() != 1 || calls.Load() != 7 || decisions.Load() != 1 {
		t.Fatal("unexpected calls", switched.Load(), calls.Load(), decisions.Load())
	}
	t.Log("first instance: 7 media, 1 decision, second instance: 1 media, unauthorized: 0")
}
