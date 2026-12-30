package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"
)

// DecisionInput shares evidence across all named questions in one request.
type DecisionInput struct {
	Text      string
	Images    []ImageContent
	Questions map[string]DecisionQuestion
}

// DecisionQuestion asks for a probability by default. Set Choices for a
// category or Levels for a score. Levels start at zero, from low to high.
type DecisionQuestion struct {
	Instructions string
	Choices      map[string]string
	Levels       []string
}

// DecisionAnswer contains one of Probability, Choice, Score or Refused.
// Probabilities uses choice names or decimal level indices as keys.
// Confidence is independent of Probability and can be absent.
type DecisionAnswer struct {
	Probability   *float64
	Choice        string
	Score         *float64
	Probabilities map[string]float64
	Confidence    *float64
	Refused       bool
}

// Decide submits one native decision request. Check Refused before using
// each answer. A decision grants no permission to take an action.
func (p ProviderConfig) Decide(ctx context.Context, model string, in DecisionInput) (map[string]DecisionAnswer, error) {
	result, err := p.DecideWithUsage(ctx, model, in)
	if err != nil {
		return nil, err
	}
	return result.Answers, nil
}

// DecisionResult includes usage only when the provider reports it.
type DecisionResult struct {
	Answers map[string]DecisionAnswer
	Usage   *Usage
}

// DecideWithUsage makes the same single request as Decide and retains token counts.
// A failed request can return a non-nil result with reported usage.
func (p ProviderConfig) DecideWithUsage(ctx context.Context, model string, in DecisionInput) (*DecisionResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	provider := p.DirectoryID
	endpoint := "/decisions"
	switch provider {
	case "typesafe":
		endpoint = "/systemone"
	case "openai", "google":
	default:
		return nil, errors.New("unsupported decision provider")
	}
	if p.LegacyRoute != "" || strings.TrimSpace(model) == "" || len(p.Models) > 0 && !slices.Contains(p.Models, model) {
		return nil, errors.New("unsupported decision route or model")
	}
	if err := p.ValidateCredentials(); err != nil {
		return nil, err
	}
	if err := ValidateBaseURL(p.BaseURL); err != nil {
		return nil, err
	}
	base, _ := url.Parse(p.BaseURL)
	if base.Scheme != "https" && base.Hostname() != "localhost" && base.Hostname() != "127.0.0.1" && base.Hostname() != "::1" {
		return nil, errors.New("decisions require HTTPS or loopback HTTP")
	}
	body, err := in.request(provider, model)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if provider == "google" {
		req.Header.Set("x-goog-api-key", p.APIKey)
	} else {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	if provider == "typesafe" && len(in.Images) > 0 {
		req.Header.Set("TypeSafe-Danger-Zone-Images", "true")
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return decisionHTTPError(provider, resp)
	}
	const maxResponse = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponse {
		return nil, errors.New("decision response too large")
	}
	return in.answers(provider, data)
}

var decisionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (in DecisionInput) request(provider, model string) ([]byte, error) {
	openAI := provider == "openai"
	if len(in.Questions) == 0 || len(in.Questions) > 1000 || openAI && len(in.Questions) > 400 || strings.TrimSpace(in.Text) == "" && len(in.Images) == 0 {
		return nil, errors.New("invalid decision input or question count")
	}
	named := map[string]JSONObject{}
	var list []JSONObject
	for name, q := range in.Questions {
		if !decisionName.MatchString(name) || strings.TrimSpace(q.Instructions) == "" || q.Choices != nil && q.Levels != nil {
			return nil, fmt.Errorf("invalid decision question %q", name)
		}
		item := JSONObject{"instructions": q.Instructions, "type": q.kind(openAI)}
		if q.Choices != nil {
			if len(q.Choices) < 2 || len(q.Choices) > 255 {
				return nil, errors.New("expected 2 to 255 choices")
			}
			var options []JSONObject
			for _, key := range slices.Sorted(maps.Keys(q.Choices)) {
				if key == "" || strings.TrimSpace(key) != key || utf8.RuneCountInString(key) > 128 || strings.IndexFunc(key, func(r rune) bool { return unicode.IsControl(r) || r != ' ' && unicode.IsSpace(r) }) >= 0 {
					return nil, errors.New("invalid decision choice")
				}
				options = append(options, JSONObject{"value": key, "description": q.Choices[key]})
			}
			if openAI {
				item["choices"] = options
			} else {
				item["criteria"] = q.Choices
			}
		}
		if q.Levels != nil {
			if len(q.Levels) < 2 || len(q.Levels) > 255 || provider != "google" && len(q.Levels) > 10 {
				return nil, errors.New("invalid decision level count")
			}
			var levels []JSONObject
			for i, level := range q.Levels {
				if strings.TrimSpace(level) == "" {
					return nil, errors.New("empty decision level")
				}
				levels = append(levels, JSONObject{"label": strconv.Itoa(i), "description": level})
			}
			if openAI {
				item["levels"] = levels
			} else {
				item["criteria"] = q.Levels
			}
		}
		if openAI {
			item["name"] = name
			list = append(list, item)
		} else {
			named[name] = item
		}
	}
	body := JSONObject{"model": model, "questions": named}
	if openAI {
		body["questions"] = list
	}
	if err := in.addEvidence(provider, body); err != nil {
		return nil, err
	}
	return json.Marshal(body)
}

func (q DecisionQuestion) kind(openAI bool) string {
	switch {
	case q.Choices != nil:
		return "choice"
	case q.Levels != nil:
		return "score"
	case openAI:
		return "predicate"
	default:
		return "noul"
	}
}

func (in DecisionInput) addEvidence(provider string, body JSONObject) error {
	var parts []JSONObject
	var state strings.Builder
	if provider == "typesafe" {
		state.WriteString(in.Text)
	}
	assets := JSONObject{}
	if in.Text != "" {
		kind := "text"
		if provider == "openai" {
			kind = "input_text"
		}
		parts = append(parts, JSONObject{"type": kind, "text": in.Text})
	}
	for _, image := range in.Images {
		raw, err := base64.StdEncoding.DecodeString(image.Data)
		if err != nil || (image.MimeType != "image/png" && image.MimeType != "image/jpeg") || http.DetectContentType(raw) != image.MimeType {
			return errors.New("expected inline PNG or JPEG")
		}
		switch provider {
		case "typesafe":
			// Jev expands asset keys anywhere in the request, including instructions.
			key := uuid.NewV4().String()
			state.WriteString("\n" + key)
			assets[key] = JSONObject{"type": "image", "format": strings.TrimPrefix(image.MimeType, "image/"), "data_base64": image.Data}
		case "openai":
			parts = append(parts, JSONObject{"type": "input_image", "image_url": "data:" + image.MimeType + ";base64," + image.Data})
		case "google":
			parts = append(parts, JSONObject{"type": "image", "mime_type": image.MimeType, "data": image.Data})
		}
	}
	switch {
	case provider == "typesafe":
		body["state"] = state.String()
		if len(assets) > 0 {
			body["assets"] = assets
		}
	case len(in.Images) == 0:
		body["input"] = in.Text
	case provider == "openai":
		body["input"] = []JSONObject{{"role": "user", "content": parts}}
	default:
		body["input"] = parts
	}
	return nil
}
