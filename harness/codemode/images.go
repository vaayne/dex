package codemode

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

const imageGlobal = "models.generateImages"
const maxImageBlock = 256 << 10

// The child receives a digest only. The invocation owns the bytes until the
// hidden tool consumes them or the call ends. Never recover a missing upload
// by issuing another provider request.
type imageRequests struct{ pending sync.Map }
type imageRequest struct {
	parent        durable.TaskID
	callID        string
	model, params ai.JSONObject
}

func (r *imageRequests) tool(call ModelCall) *durable.ToolRegistration {
	return modelTool("generateImages", func(ctx context.Context, model, _ ai.JSONObject, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		key, _ := model["digest"].(string)
		value, _ := r.pending.Load(key)
		req, ok := value.(*imageRequest)
		if !ok {
			return durable.ToolExecutionResult{}, errors.New("image request unavailable or interrupted")
		}
		child, err := api.GetTask(ctx, api.TaskID())
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		if child == nil || child.Owner == nil || *child.Owner != req.parent || api.CallID() != req.callID || !r.pending.CompareAndDelete(key, req) {
			return durable.ToolExecutionResult{}, errors.New("image request does not belong to this call")
		}
		return call(ctx, req.model, req.params, api)
	})
}

func (i *invocation) imageCall(ctx context.Context, call Call, model, params ai.JSONObject) (Outcome, durable.NestedToolExecutionResult, error) {
	var empty durable.NestedToolExecutionResult
	if !i.imagesEnabled {
		return Outcome{}, empty, errors.New("image tool unavailable")
	}
	// Custom ModelCall implementations may resolve an ID without a provider.
	id, _ := model["id"].(string)
	provider, hasProvider := model["provider"]
	if id == "" || len(model) > 2 || len(model) == 2 && !hasProvider {
		return Outcome{Message: new("expected only provider and id")}, empty, nil
	}
	if name, ok := provider.(string); hasProvider && (!ok || name == "") {
		return Outcome{Message: new("invalid image provider")}, empty, nil
	}
	if _, err := imageInput(params); err != nil {
		return Outcome{Message: new(err.Error())}, empty, nil
	}
	req := &imageRequest{parent: i.api.TaskID(), callID: fmt.Sprintf("%s/c%d", i.api.CallID(), call.ID), model: model, params: params}
	digest := sha256.New()
	fmt.Fprintf(digest, "%d/%d/", req.parent, call.ID)
	digest.Write(call.Args)
	key := fmt.Sprintf("%x", digest.Sum(nil))
	if _, loaded := i.images.pending.LoadOrStore(key, req); loaded {
		return Outcome{}, empty, errors.New("image call already active")
	}
	defer i.images.pending.CompareAndDelete(key, req)
	raw, err := json.Marshal(ai.JSONObject{"model": ai.JSONObject{"digest": key}, "context": ai.JSONObject{}})
	if err != nil {
		return Outcome{}, empty, err
	}
	call.Args = raw
	call.Name = "__codemode_" + imageGlobal
	return i.nested(ctx, call)
}

func imageInput(params ai.JSONObject) (durable.MediaInput, error) {
	blocks, _ := params["input"].([]any)
	if len(params) != 1 || len(blocks) == 0 {
		return durable.MediaInput{}, errors.New("expected input blocks")
	}
	var texts []string
	in := durable.MediaInput{Operation: ai.ImageGeneration}
	for _, block := range blocks {
		b, _ := block.(map[string]any)
		switch b["type"] {
		case "text":
			text, ok := b["text"].(string)
			if !ok || len(b) != 2 {
				return durable.MediaInput{}, errors.New("invalid text block")
			}
			texts = append(texts, text)
		case "image":
			data, _ := b["data"].(string)
			if len(b) != 3 || b["mimeType"] != "image/png" || in.Data != nil || data == "" || len(data) > maxImageBlock {
				return durable.MediaInput{}, errors.New("expected one inline PNG within the script limit")
			}
			src, err := base64.StdEncoding.Strict().DecodeString(data)
			if err != nil || len(src) == 0 {
				return durable.MediaInput{}, errors.New("invalid base64 PNG")
			}
			in.Operation = ai.ImageEdit
			in.Data = src
		default:
			return durable.MediaInput{}, errors.New("expected text or PNG")
		}
	}
	in.Text = strings.Join(texts, "\n")
	if strings.TrimSpace(in.Text) == "" || utf8.RuneCountInString(in.Text) > 32000 {
		return durable.MediaInput{}, errors.New("expected a prompt of 1 to 32000 characters")
	}
	return in, nil
}

// GenerateImages returns a reference. Code Mode resolves it only at delivery.
func GenerateImages(ctx context.Context, model, params ai.JSONObject, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
	var empty durable.ToolExecutionResult
	provider, _ := model["provider"].(string)
	id, _ := model["id"].(string)
	if provider == "" || id == "" || len(model) != 2 {
		return empty, errors.New("expected only provider and id")
	}
	in, err := imageInput(params)
	if err != nil {
		return empty, err
	}
	result, err := api.Media(ctx, "generateImages", durable.ModelRef{Provider: provider, ModelID: id}, in)
	if err != nil {
		return empty, err
	}
	if base64.StdEncoding.EncodedLen(len(result.Image.Data)) > maxImageBlock {
		return empty, errors.New("PNG exceeds script output limit")
	}
	return durable.ToolExecutionResult{HasStructuredOutput: true, StructuredOutput: ai.JSONObject{"receipt": result.Receipt, "provider": provider, "model": id}}, nil
}

// A script can suspend after it receives an image. Recheck before publishing
// its return value or committing any store writes.
func (i *invocation) checkImages(ctx context.Context, restored bool) error {
	for _, entry := range i.journal.Entries {
		if entry.Detail != nil && entry.Detail.Name == imageGlobal && entry.Outcome != nil {
			if _, err := i.imageOutcome(ctx, *entry.Outcome, restored || entry.ID <= i.priorCalls); err != nil {
				return err
			}
		}
	}
	return nil
}

// A completed child and a completed journal entry must pass the same check.
// Legacy inline results have no trusted binding to a media step.
func (i *invocation) imageOutcome(ctx context.Context, out Outcome, replay bool) (Outcome, error) {
	if out.Message != nil {
		return out, nil
	}
	if !i.imagesEnabled {
		return Outcome{}, errors.New("image tool unavailable")
	}
	var ref struct {
		Receipt  durable.MediaReceipt `json:"receipt"`
		Provider string               `json:"provider"`
		Model    string               `json:"model"`
	}
	if err := json.Unmarshal(out.Value, &ref); err != nil || ref.Receipt.Key == "" {
		if replay {
			return Outcome{}, errors.New("cannot replay an unbound image result")
		}
		return out, nil
	}
	image, err := i.api.ReadImage(ctx, ref.Receipt)
	if err != nil {
		return Outcome{}, err
	}
	block := ai.JSONObject{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(image.Data)}
	data, err := json.Marshal(ai.JSONObject{"output": []any{block}, "provider": ref.Provider, "model": ref.Model, "stopReason": "stop"})
	return Outcome{Value: data}, err
}

func journalArgs(call Call) []byte {
	if !call.Global || call.Name != imageGlobal {
		return call.Args
	}
	data, _ := json.Marshal(fmt.Sprintf("%x", sha256.Sum256(call.Args)))
	return data
}
