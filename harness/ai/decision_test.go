package ai_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func ticket() ai.DecisionInput {
	return ai.DecisionInput{Text: "订单重复扣款，服务仍可用", Questions: map[string]ai.DecisionQuestion{
		"charge": {Instructions: "是否涉及收费？"},
		"team":   {Instructions: "归属团队？", Choices: map[string]string{"billing": "收费", "technical": "故障", "other": "其他"}},
		"impact": {Instructions: "影响等级？", Levels: []string{"低：无损失", "中：有损失但可用", "高：不可用"}},
	}}
}

const named = `{"answers":{
"team":{"type":"choice","choice":"billing","confidence":0.85,"probabilities":{"billing":0.9,"other":0.1,"technical":0}},
"impact":{"type":"score","score":0.75,"confidence":0.6,"legend":{"0":"低：无损失","1":"中：有损失但可用","2":"高：不可用"},"probabilities":{"2":0,"1":0.75,"0":0.25}},
"charge":{"type":"noul","noul":0.92,"confidence":0.84}}}`
const ordered = `{"answers":[
{"name":"impact","type":"score","score":0.75,"confidence":0.6,"probabilities":[{"value":2,"label":"2","probability":0},{"value":0,"label":"0","probability":0.25},{"value":1,"label":"1","probability":0.75}]},
{"name":"team","type":"choice","choice":"billing","confidence":0.85,"probabilities":[{"value":"other","probability":0.1},{"value":"technical","probability":0},{"value":"billing","probability":0.9}]},
{"name":"charge","type":"predicate","probability":0.92}]}`

func TestUserDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ provider, model, version, path, reply string }{
		{"typesafe", "jev-latest", "/v1", "/systemone", named},
		{"google", "gemini-decision-2", "/v1beta", "/decisions", named},
		{"openai", "gpt-6-luna", "/v1", "/decisions", ordered},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			t.Parallel()
			// Given a private endpoint and a shared image.
			in := ticket()
			var pngData bytes.Buffer
			if err := png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 280, 280))); err != nil {
				t.Fatal(err)
			}
			in.Images = []ai.ImageContent{{MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngData.Bytes())}}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body ai.JSONObject
				if err := json.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != tc.version+tc.path || body["model"] != tc.model {
					t.Error(r.URL, body)
				}
				if tc.provider == "google" {
					if r.Header.Get("x-goog-api-key") != tc.provider {
						t.Error("wrong Google key")
					}
				} else if r.Header.Get("Authorization") != "Bearer "+tc.provider {
					t.Error("wrong bearer")
				}
				checkDecisionRequest(t, tc.provider, r.Header, body, in)
				fmt.Fprint(w, tc.reply)
			}))
			defer server.Close()
			// When the caller submits all questions together.
			p := ai.ProviderConfig{DirectoryID: tc.provider, APIKey: tc.provider, BaseURL: server.URL + tc.version}
			a, err := p.Decide(t.Context(), tc.model, in)
			// Then the caller gets typed values by name.
			if err != nil || calls.Load() != 1 {
				t.Fatal(err, calls.Load())
			}
			if *a["charge"].Probability != 0.92 || a["team"].Choice != "billing" || a["team"].Probabilities["other"] != 0.1 || *a["impact"].Score != 0.75 || a["impact"].Probabilities["0"] != 0.25 || *a["impact"].Confidence != 0.6 {
				t.Fatal(a)
			}
		})
	}
}

func checkDecisionRequest(t *testing.T, provider string, h http.Header, b ai.JSONObject, in ai.DecisionInput) {
	t.Helper()
	data := in.Images[0].Data
	if provider == "openai" {
		msg := b["input"].([]any)[0].(ai.JSONObject)
		parts := msg["content"].([]any)
		if msg["role"] != "user" || parts[0].(ai.JSONObject)["text"] != in.Text || parts[1].(ai.JSONObject)["image_url"] != "data:image/png;base64,"+data {
			t.Error(msg)
		}
		questions := map[string]ai.JSONObject{}
		for _, v := range b["questions"].([]any) {
			q := v.(ai.JSONObject)
			questions[q["name"].(string)] = q
		}
		if questions["charge"]["type"] != "predicate" || questions["team"]["choices"].([]any)[0].(ai.JSONObject)["value"] != "billing" || questions["impact"]["levels"].([]any)[1].(ai.JSONObject)["description"] != in.Questions["impact"].Levels[1] {
			t.Error(questions)
		}
		return
	}
	if provider == "typesafe" {
		key, ok := strings.CutPrefix(b["state"].(string), in.Text+"\n")
		if !ok || h.Get("TypeSafe-Danger-Zone-Images") != "true" || b["assets"].(ai.JSONObject)[key].(ai.JSONObject)["data_base64"] != data {
			t.Error(b)
		}
	} else {
		parts := b["input"].([]any)
		if parts[0].(ai.JSONObject)["text"] != in.Text || parts[1].(ai.JSONObject)["data"] != data || parts[1].(ai.JSONObject)["mime_type"] != "image/png" {
			t.Error(parts)
		}
	}
	qs := b["questions"].(ai.JSONObject)
	if qs["charge"].(ai.JSONObject)["type"] != "noul" || qs["team"].(ai.JSONObject)["criteria"].(ai.JSONObject)["billing"] != "收费" || qs["impact"].(ai.JSONObject)["criteria"].([]any)[1] != in.Questions["impact"].Levels[1] {
		t.Error(qs)
	}
}

func TestDecisionFailures(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{
		"bad JSON", "{}", strings.Replace(named, "charge", "else", 1), strings.Replace(named, "noul", "score", 1),
		strings.Replace(named, "billing", "sales", 1), strings.Replace(named, "0.92", "null", 1),
		strings.Replace(named, "0.92", "1.01", 1), strings.Replace(named, "0.85", "-1", 1),
		strings.Replace(named, "0.9", "null", 1), strings.Replace(named, "0.75", "3", 1),
		strings.Replace(named, "technical", "wrong", 1), strings.Replace(named, "0.25", "0.1", 1),
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, reply) }))
		p := ai.ProviderConfig{DirectoryID: "google", APIKey: "test", BaseURL: server.URL + "/v1beta"}
		a, err := p.Decide(t.Context(), "model", ticket())
		server.Close()
		if err == nil || a != nil {
			t.Errorf("accepted %s", reply)
		}
	}
}

func TestDecisionRefusal(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, strings.Replace(ordered, `"predicate","probability":0.92`, `"refusal"`, 1))
	}))
	defer server.Close()
	p := ai.ProviderConfig{DirectoryID: "openai", APIKey: "test", BaseURL: server.URL + "/v1"}
	a, err := p.Decide(t.Context(), "model", ticket())
	if err != nil || !a["charge"].Refused || a["charge"].Probability != nil || a["team"].Choice != "billing" {
		t.Fatal(a, err)
	}
}

func TestDecisionBeforeSend(t *testing.T) {
	t.Parallel()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { count.Add(1); w.WriteHeader(http.StatusTooManyRequests) }))
	defer server.Close()
	p := ai.ProviderConfig{DirectoryID: "openai", APIKey: "test", BaseURL: server.URL + "/v1", Models: []string{"model"}}
	for _, in := range []ai.DecisionInput{{}, {Text: "x", Questions: map[string]ai.DecisionQuestion{"a": {Instructions: "x", Levels: make([]string, 11)}}}, {Images: []ai.ImageContent{{Data: "https://example.org"}}, Questions: ticket().Questions}} {
		if _, err := p.Decide(t.Context(), "model", in); err == nil {
			t.Error("accepted invalid input")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Decide(ctx, "model", ticket()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := p.Decide(t.Context(), "other", ticket()); err == nil {
		t.Fatal("unexpected model")
	}
	p.DirectoryID = "unsupported"
	if _, err := p.Decide(t.Context(), "model", ticket()); err == nil || count.Load() != 0 {
		t.Fatal(err, count.Load())
	}
	p.DirectoryID = "openai"
	if _, err := p.Decide(t.Context(), "model", ticket()); err == nil || !strings.Contains(err.Error(), "429") || count.Load() != 1 {
		t.Fatal(err, count.Load())
	}
}

func TestDecisionInstanceIsolation(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"first", "second"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body ai.JSONObject
				if err := json.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
					return
				}
				if body["model"] != "jev-latest" || body["state"] != ticket().Text || r.Header.Get("Authorization") != "Bearer "+id || r.Header.Get("TypeSafe-Danger-Zone-Images") != "" {
					t.Error("wrong instance or evidence")
				}
				fmt.Fprint(w, `{"answers":{"charge":{"type":"noul","noul":0}}}`)
			}))
			defer server.Close()
			p := ai.ProviderConfig{ID: id, DirectoryID: "typesafe", BaseURL: server.URL + "/v1", APIKey: id}
			in := ticket()
			delete(in.Questions, "team")
			delete(in.Questions, "impact")
			a, err := p.Decide(t.Context(), "jev-latest", in)
			if err != nil || a["charge"].Confidence != nil || *a["charge"].Probability != 0 {
				t.Fatal(a, err)
			}
		})
	}
}

func TestDecisionLevelLimits(t *testing.T) {
	t.Parallel()
	for provider, limit := range map[string]int{"typesafe": 10, "openai": 10, "google": 255} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer server.Close()
			p := ai.ProviderConfig{DirectoryID: provider, BaseURL: server.URL, APIKey: "test"}
			levels := make([]string, limit+1)
			for i := range levels {
				levels[i] = fmt.Sprintf("Level %d", i)
			}
			for _, n := range []int{limit, limit + 1} {
				in := ai.DecisionInput{Text: "test", Questions: map[string]ai.DecisionQuestion{"impact": {Instructions: "Rate impact", Levels: levels[:n]}}}
				_, err := p.Decide(t.Context(), "model", in)
				failure, sent := errors.AsType[*ai.DecisionHTTPError](err)
				if calls.Load() != 1 || err == nil || sent != (n == limit) || sent && failure.StatusCode != http.StatusTooManyRequests {
					t.Errorf("%d levels: %d calls, error %v", n, calls.Load(), err)
				}
			}
		})
	}
}

func TestDecisionJevFields(t *testing.T) {
	t.Parallel()
	const legend = `"legend":{"0":"低：无损失","1":"中：有损失但可用","2":"高：不可用"},`
	for _, tc := range []struct{ field, replacement string }{
		{`"confidence":0.85,`, ""}, {`"confidence":0.85`, `"confidence":null`},
		{`"confidence":0.6,`, ""}, {`"confidence":0.6`, `"confidence":null`},
		{legend, ""}, {legend, `"legend":null,`},
		{`,"2":"高：不可用"`, ""}, {`"2":"高：不可用"`, `"2":"wrong"`},
		{`"2":"高：不可用"`, `"2":"高：不可用","3":"extra"`},
	} {
		reply := strings.Replace(named, tc.field, tc.replacement, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, reply) }))
		p := ai.ProviderConfig{DirectoryID: "typesafe", BaseURL: server.URL, APIKey: "test"}
		a, err := p.Decide(t.Context(), "model", ticket())
		server.Close()
		if err == nil || a != nil {
			t.Errorf("accepted %s -> %s", tc.field, tc.replacement)
		}
	}
}

func TestDecisionGoogleSafety(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ code, want string }{
		{"safety", "safety"}, {"prohibited_content", "prohibited_content"}, {"blocklist", "blocklist"},
		{"image_safety", "image_safety"}, {"content_blocked", "content_blocked"}, {"invalid_argument", ""}, {"oversize", ""}, {"malformed", ""},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			switch tc.code {
			case "oversize":
				fmt.Fprint(w, `{"error":{"code":"safety"}}`+strings.Repeat(" ", 64<<10))
			case "malformed":
				fmt.Fprint(w, `{"error":{"code":"safety"}`)
			default:
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"private data"}}`, tc.code)
			}
		}))
		p := ai.ProviderConfig{DirectoryID: "google", BaseURL: server.URL, APIKey: "test"}
		a, err := p.Decide(t.Context(), "model", ticket())
		server.Close()
		failure, ok := errors.AsType[*ai.DecisionHTTPError](err)
		if !ok || a != nil || failure.StatusCode != http.StatusBadRequest || failure.SafetyCode != tc.want || strings.Contains(err.Error(), "private data") || strings.Contains(err.Error(), "invalid_argument") {
			t.Errorf("code %q: %v", tc.code, err)
		}
	}
}
