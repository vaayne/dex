package ai

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
)

// DecisionHTTPError exposes the HTTP status and a recognized Google safety
// code. Other errors have an empty SafetyCode. Provider messages can include
// private input and must stay out of the error.
type DecisionHTTPError struct {
	StatusCode int
	SafetyCode string
}

func (e *DecisionHTTPError) Error() string {
	message := fmt.Sprintf("decision provider HTTP %d", e.StatusCode)
	if e.SafetyCode != "" {
		return message + " (" + e.SafetyCode + ")"
	}
	return message
}

func decisionHTTPError(provider string, resp *http.Response) (*DecisionResult, error) {
	failure := &DecisionHTTPError{StatusCode: resp.StatusCode}

	var body struct {
		Usage jsontext.Value `json:"usage"`
		Error jsontext.Value `json:"error"`
	}
	const maxErrorBody = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	if err != nil || len(data) > maxErrorBody || json.Unmarshal(data, &body) != nil {
		return nil, failure
	}
	if provider == "google" && resp.StatusCode == http.StatusBadRequest {
		var detail struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(body.Error, &detail) == nil {
			switch detail.Code {
			case "safety", "prohibited_content", "blocklist", "image_safety", "content_blocked":
				failure.SafetyCode = detail.Code
			}
		}
	}
	return &DecisionResult{Usage: decisionUsage(body.Usage)}, failure
}

type decisionWireAnswer struct {
	Name          string            `json:"name"`
	Type          string            `json:"type"`
	Noul          *float64          `json:"noul"`
	Probability   *float64          `json:"probability"`
	Choice        string            `json:"choice"`
	Score         *float64          `json:"score"`
	Confidence    *float64          `json:"confidence"`
	Probabilities jsontext.Value    `json:"probabilities"`
	Legend        map[string]string `json:"legend"`
}

func (in DecisionInput) answers(provider string, data []byte) (*DecisionResult, error) {
	var envelope struct {
		Usage   jsontext.Value `json:"usage"`
		Answers jsontext.Value `json:"answers"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	answers, err := in.decodeAnswers(provider, envelope.Answers)
	return &DecisionResult{Answers: answers, Usage: decisionUsage(envelope.Usage)}, err
}

func (in DecisionInput) decodeAnswers(provider string, data jsontext.Value) (map[string]DecisionAnswer, error) {
	openAI := provider == "openai"
	named := map[string]decisionWireAnswer{}
	if openAI {
		var ordered []decisionWireAnswer
		if err := json.Unmarshal(data, &ordered); err != nil {
			return nil, err
		}
		for _, a := range ordered {
			if _, ok := named[a.Name]; ok {
				return nil, errors.New("duplicate decision answer")
			}
			named[a.Name] = a
		}
	} else {
		if err := json.Unmarshal(data, &named); err != nil {
			return nil, err
		}
	}
	if len(named) != len(in.Questions) {
		return nil, errors.New("unexpected decision answer count")
	}
	out := make(map[string]DecisionAnswer, len(named))
	for name, q := range in.Questions {
		a := named[name]
		if openAI && a.Type == "refusal" {
			out[name] = DecisionAnswer{Refused: true}
			continue
		}
		if a.Type != q.kind(openAI) {
			return nil, fmt.Errorf("missing or wrong decision answer for %q", name)
		}
		if provider == "typesafe" {
			if (a.Type == "choice" || a.Type == "score") && a.Confidence == nil {
				return nil, fmt.Errorf("decision %q: missing confidence", name)
			}
			if a.Type == "score" && len(a.Legend) != len(q.Levels) {
				return nil, fmt.Errorf("decision %q: invalid score legend", name)
			}
		}
		answer, err := a.validate(q, openAI)
		if err != nil {
			return nil, fmt.Errorf("decision %q: %w", name, err)
		}
		out[name] = answer
	}
	return out, nil
}

// Cache counts are part of input_tokens. Omit malformed optional usage instead
// of discarding a valid answer or estimating a charge.
func decisionUsage(data jsontext.Value) *Usage {
	var raw struct {
		Input   *int `json:"input_tokens"`
		Output  *int `json:"output_tokens"`
		Details struct {
			Read  int `json:"cached_tokens"`
			Write int `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	}
	if len(data) == 0 || json.Unmarshal(data, &raw) != nil || raw.Input == nil && raw.Output == nil {
		return nil
	}
	var input, output int
	if raw.Input != nil {
		input = *raw.Input
	}
	if raw.Output != nil {
		output = *raw.Output
	}
	read, write := raw.Details.Read, raw.Details.Write
	if input < 0 || output < 0 || read < 0 || write < 0 || read > input || write > input-read || output > math.MaxInt-input {
		return nil
	}
	return &Usage{Input: input - read - write, Output: output, CacheRead: read, CacheWrite: write, TotalTokens: input + output}
}

func validProbability(p *float64) bool { return p != nil && *p >= 0 && *p <= 1 }

func (a decisionWireAnswer) validate(q DecisionQuestion, openAI bool) (DecisionAnswer, error) {
	if a.Confidence != nil && !validProbability(a.Confidence) {
		return DecisionAnswer{}, errors.New("invalid confidence")
	}
	result := DecisionAnswer{Confidence: a.Confidence}
	switch a.Type {
	case "predicate", "noul":
		result.Probability = a.Noul
		if openAI {
			result.Probability = a.Probability
		}
		if !validProbability(result.Probability) {
			return DecisionAnswer{}, errors.New("invalid probability")
		}
		return result, nil
	case "choice":
		if _, ok := q.Choices[a.Choice]; !ok {
			return DecisionAnswer{}, errors.New("unexpected choice")
		}
		result.Choice = a.Choice
	case "score":
		if a.Score == nil || *a.Score < 0 || *a.Score > float64(len(q.Levels)-1) {
			return DecisionAnswer{}, errors.New("invalid score")
		}
		result.Score = a.Score
	}
	dist, err := a.distribution(openAI)
	if err != nil {
		return DecisionAnswer{}, err
	}
	if len(dist) != len(q.Choices)+len(q.Levels) {
		return DecisionAnswer{}, errors.New("incomplete distribution")
	}
	result.Probabilities = make(map[string]float64, len(dist))
	var sum float64
	for key, p := range dist {
		if !validProbability(p) {
			return DecisionAnswer{}, errors.New("invalid distribution probability")
		}
		if q.Levels != nil {
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(q.Levels) || strconv.Itoa(i) != key || a.Legend != nil && a.Legend[key] != q.Levels[i] {
				return DecisionAnswer{}, errors.New("unexpected score level")
			}
		} else if _, ok := q.Choices[key]; !ok {
			return DecisionAnswer{}, errors.New("unknown distribution choice")
		}
		sum += *p
		result.Probabilities[key] = *p
	}
	// Published examples round each probability, including totals of 1.01.
	if math.Abs(sum-1) > 0.011 {
		return DecisionAnswer{}, errors.New("invalid distribution total")
	}
	return result, nil
}

func (a decisionWireAnswer) distribution(openAI bool) (map[string]*float64, error) {
	var dist map[string]*float64
	if !openAI {
		err := json.Unmarshal(a.Probabilities, &dist)
		return dist, err
	}
	var values []struct {
		Value       any      `json:"value"`
		Probability *float64 `json:"probability"`
	}
	if err := json.Unmarshal(a.Probabilities, &values); err != nil {
		return nil, err
	}
	dist = make(map[string]*float64, len(values))
	for _, v := range values {
		key, ok := v.Value.(string)
		if a.Type == "score" {
			index, numeric := v.Value.(float64)
			if !numeric {
				return nil, errors.New("expected numeric score index")
			}
			key = strconv.FormatFloat(index, 'f', -1, 64)
		} else if !ok {
			return nil, errors.New("expected string choice")
		}
		if _, exists := dist[key]; exists {
			return nil, errors.New("duplicate distribution value")
		}
		dist[key] = v.Probability
	}
	return dist, nil
}
