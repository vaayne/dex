package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// MediaResolver checks consent and selects a trusted instance on every call,
// including replay. A direct call has no conversation or task.
type MediaResolver func(context.Context, durable.ConversationID, durable.TaskID, durable.ModelRef, ai.Operation) (ai.ProviderConfig, bool)

var ErrMediaDenied = errors.New("media operation denied for this instance or model")
var ErrMediaInterrupted = errors.New("media step in progress or interrupted; outcome unknown")

func (h *harness) authorizeMedia(ctx context.Context, task durable.RawTask, ref durable.ModelRef, op ai.Operation) (ai.ProviderConfig, error) {
	if err := ctx.Err(); err != nil {
		return ai.ProviderConfig{}, err
	}
	if h.options.ResolveMedia == nil || h.options.ReadOnly || ref.Provider == "" || ref.ModelID == "" {
		return ai.ProviderConfig{}, ErrMediaDenied
	}
	p, ok := h.options.ResolveMedia(ctx, task.ConversationID, task.ID, ref, op)
	allowed := p.ModelConfigs[ref.ModelID].Operation
	image := op == ai.ImageGeneration || op == ai.ImageEdit
	if !ok || p.ID != ref.Provider || !slices.Contains(p.Models, ref.ModelID) || (allowed != op && (!image || allowed != ai.ImageGenerationAndEdit)) {
		return ai.ProviderConfig{}, ErrMediaDenied
	}
	return p, ctx.Err()
}

func (h *harness) resolveMedia(ctx context.Context, task durable.RawTask, ref durable.ModelRef, in durable.MediaInput) (ai.ProviderConfig, error) {
	p, err := h.authorizeMedia(ctx, task, ref, in.Operation)
	if err != nil {
		return ai.ProviderConfig{}, err
	}
	valid := false
	switch in.Operation {
	case ai.ImageGenerationAndEdit:
		return ai.ProviderConfig{}, ErrMediaDenied
	case ai.ImageGeneration, ai.ImageEdit:
		valid = (in.Operation == ai.ImageEdit) == (len(in.Data) > 0) && len(in.Data) <= 16<<20 && len(in.Text) <= 128000 && in.Voice == "" && in.Language == ""
	case ai.Transcription:
		valid = len(in.Data) > 0 && len(in.Data) <= 20<<20 && in.Text == "" && in.Voice == "" && len(in.Language) <= 64
	case ai.SpeechSynthesis:
		valid = len(in.Data) == 0 && len(in.Text) <= 16384 && len(in.Voice) <= 256 && in.Language == ""
	}
	if !valid {
		return ai.ProviderConfig{}, errors.New("unsupported media input or byte limit exceeded")
	}
	return p, ctx.Err()
}

// Media makes a single direct request. Only task calls have a replay journal and ledger.
func (h *harness) Media(ctx context.Context, ref durable.ModelRef, in durable.MediaInput) (durable.MediaResult, error) {
	return h.media(ctx, durable.RawTask{}, ref, in)
}

func (h *harness) MediaForConversation(ctx context.Context, id durable.ConversationID, ref durable.ModelRef, in durable.MediaInput) (durable.MediaResult, error) {
	return h.media(ctx, durable.RawTask{ConversationID: id}, ref, in)
}

func (h *harness) media(ctx context.Context, task durable.RawTask, ref durable.ModelRef, in durable.MediaInput) (durable.MediaResult, error) {
	p, err := h.resolveMedia(ctx, task, ref, in)
	if err != nil {
		return durable.MediaResult{}, err
	}
	return requestMedia(ctx, p, ref.ModelID, in)
}

func requestMedia(ctx context.Context, p ai.ProviderConfig, id string, in durable.MediaInput) (out durable.MediaResult, err error) {
	switch in.Operation {
	case ai.ImageGenerationAndEdit:
		return out, ErrMediaDenied
	case ai.ImageGeneration:
		out.Image, err = p.GenerateImage(ctx, id, in.Text)
	case ai.ImageEdit:
		out.Image, err = p.EditImage(ctx, id, in.Text, in.Data)
	case ai.Transcription:
		out.Transcript, out.Usage, err = p.TranscribeWithUsage(ctx, id, ai.TranscriptionInput{Name: "input.wav", Language: in.Language, Audio: bytes.NewReader(in.Data)})
	case ai.SpeechSynthesis:
		out.Audio, err = p.Synthesize(ctx, id, in.Text, in.Voice)
		out.Usage, out.Audio.Usage = out.Audio.Usage, nil
	}
	if out.Image.Usage != nil {
		out.Usage = out.Image.Usage
		out.Image.Usage = nil
	}
	return out, err
}

type mediaMemo struct {
	Revision string `json:"revision,omitempty"`
	durable.MediaResult
	Model     durable.ModelRef `json:"model"`
	Operation ai.Operation     `json:"operation"`
	Failure   string           `json:"failure,omitempty"`
}

func (a hookAPI) Media(ctx context.Context, step string, ref durable.ModelRef, in durable.MediaInput) (durable.MediaResult, error) {
	var out durable.MediaResult
	if strings.TrimSpace(step) == "" {
		return out, errors.New("media step required")
	}
	p, err := a.resolveMedia(ctx, a.task, ref, in)
	if err != nil {
		return out, err
	}
	data, err := json.Marshal([]any{step, ref, in})
	if err != nil {
		return out, errors.New("invalid media input")
	}
	key := fmt.Sprintf("media:v1:%x", sha256.Sum256(data))
	// Commit the claim before dispatch. A crash can lose a request, never duplicate one.
	prior, err := a.commit(ctx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(a.TaskID())
		if err != nil {
			return nil, err
		}
		if task == nil || task.AbortRequested || task.State.Status != durable.TaskRunning {
			return nil, context.Canceled
		}
		if saved, ok := task.Memos[key]; ok {
			if saved == "pending" {
				return nil, ErrMediaInterrupted
			}
			return saved, nil
		}
		if task.Memos == nil {
			task.Memos = make(durable.JSONObject)
		}
		task.Memos[key] = "pending"
		return nil, tx.SaveTask(*task)
	})
	if err != nil {
		return out, err
	}
	receipt := durable.MediaReceipt{TaskID: a.TaskID(), Key: key}
	if prior != nil {
		saved, err := durable.FromJSONValue[mediaMemo](prior)
		if err != nil {
			return out, err
		}
		if saved.Revision != p.MediaRevision {
			return out, ErrMediaDenied
		}
		if saved.Failure != "" {
			return saved.MediaResult, errors.New(saved.Failure)
		}
		saved.Receipt = receipt
		return saved.MediaResult, nil
	}
	out, callErr := requestMedia(ctx, p, ref.ModelID, in)
	memo := mediaMemo{Revision: p.MediaRevision, MediaResult: out, Model: ref, Operation: in.Operation}
	if callErr != nil {
		if ctx.Err() != nil || out.Usage == nil && (errors.Is(callErr, ai.ErrAudioOutcomeUnknown) || errors.Is(callErr, ai.ErrImageOutcomeUnknown)) {
			return out, callErr
		}
		// The media adapters expose fixed validation messages and HTTP status only.
		memo.Failure = callErr.Error()
	}
	_, err = a.commit(ctx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(a.TaskID())
		if err != nil {
			return nil, err
		}
		if task == nil || task.Memos[key] != "pending" {
			return nil, ErrMediaInterrupted
		}
		if out.Usage != nil {
			if err := RecordUsage(tx, task.ConversationID, UsageModels, ref.Provider+"/"+ref.ModelID, *out.Usage); err != nil {
				return nil, err
			}
		}
		task.Memos[key] = memo
		return nil, tx.SaveTask(*task)
	})
	if err != nil {
		return durable.MediaResult{}, errors.Join(ErrMediaInterrupted, err)
	}
	if callErr == nil {
		current, err := a.authorizeMedia(ctx, a.task, ref, in.Operation)
		if err != nil {
			return durable.MediaResult{}, err
		}
		if current.MediaRevision != p.MediaRevision {
			return durable.MediaResult{}, ErrMediaDenied
		}
		out.Receipt = receipt
	}
	return out, callErr
}

// ReadImage resolves only an owned child's saved output. Never dispatch on a miss.
func (a *toolAPI) ReadImage(ctx context.Context, receipt durable.MediaReceipt) (ai.Image, error) {
	child, err := a.GetTask(ctx, receipt.TaskID)
	if err != nil {
		return ai.Image{}, err
	}
	if child == nil || child.Owner == nil || *child.Owner != a.TaskID() || child.ConversationID != a.ConversationID() || !strings.HasPrefix(receipt.Key, "media:v1:") {
		return ai.Image{}, ErrMediaDenied
	}
	memo, err := durable.FromJSONValue[mediaMemo](child.Memos[receipt.Key])
	if err != nil || memo.Failure != "" || len(memo.Image.Data) == 0 || (memo.Operation != ai.ImageGeneration && memo.Operation != ai.ImageEdit) {
		return ai.Image{}, ErrMediaDenied
	}
	p, err := a.authorizeMedia(ctx, *child, memo.Model, memo.Operation)
	if err != nil {
		return ai.Image{}, err
	}
	if p.MediaRevision != memo.Revision {
		return ai.Image{}, ErrMediaDenied
	}
	return memo.Image, nil
}
