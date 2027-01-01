package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"uuid"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
)

const mediaWAVLimit = 20 << 20

type mediaOperation struct {
	op                         ai.Operation
	binding, name, description string
	required                   []string
}

var mediaOperations = []mediaOperation{
	{ai.ImageGeneration, "image.generate", "image_generate", "Generate a PNG from text. Returns a Bot upload ID.", []string{"text"}},
	{ai.ImageEdit, "image.edit", "image_edit", "Edit a PNG by Bot upload ID and text. Returns a new upload ID.", []string{"text", "uploadId"}},
	{ai.Transcription, "audio.transcribe", "audio_transcribe", "Transcribe an authorized WAV by Bot upload ID. Only send audio with user consent.", []string{"uploadId"}},
	{ai.SpeechSynthesis, "audio.synthesize", "audio_synthesize", "Synthesize text with a voice. Returns a WAV upload ID.", []string{"text", "voice"}},
}

// Pin each registration to one grant. Do not keep the credentials in the catalog.
func (a *Bots) mediaTools(ctx context.Context, botID string, cli CLITools, lookup func(context.Context, string, string) (string, string, string, error), toolProvider func(context.Context, string, string, string) (ai.ProviderConfig, error)) (*Extension, codemode.ModelCall, harness.MediaResolver) {
	if botID == "" || lookup == nil || toolProvider == nil {
		return nil, nil, nil
	}
	ext := &Extension{Name: "media"}
	var images codemode.ModelCall
	var imageChecks []func(context.Context) bool
	grants := map[ai.Operation]func(context.Context, durable.ModelRef) (ai.ProviderConfig, bool){}
	for _, spec := range mediaOperations {
		id, model, revision, err := lookup(ctx, botID, spec.binding)
		if err != nil || id == "" || model == "" || revision == "" {
			continue
		}
		ref := durable.ModelRef{Provider: id, ModelID: model}
		current := func(ctx context.Context) bool {
			if ctx.Err() != nil {
				return false
			}
			p, m, v, err := lookup(ctx, botID, spec.binding)
			return err == nil && ctx.Err() == nil && p == id && m == model && v == revision
		}
		resolve := func(ctx context.Context, want durable.ModelRef) (ai.ProviderConfig, bool) {
			if want != ref || !current(ctx) {
				return ai.ProviderConfig{}, false
			}
			p, err := toolProvider(ctx, botID, spec.binding, revision)
			if err != nil || ctx.Err() != nil || p.ID != id || !slices.Contains(p.Models, model) || p.ValidateMediaModel(model, spec.op) != nil {
				return ai.ProviderConfig{}, false
			}
			p.MediaRevision = revision
			return p, true
		}
		if _, ok := resolve(ctx, ref); !ok {
			continue
		}
		grants[spec.op] = resolve
		if spec.op == ai.ImageGeneration || spec.op == ai.ImageEdit {
			images = codemode.GenerateImages
			imageChecks = append(imageChecks, current)
		}
		props := map[string]any{}
		for _, key := range spec.required {
			props[key] = map[string]any{"type": "string", "minLength": 1}
		}
		if spec.op == ai.Transcription {
			props["language"] = map[string]any{"type": "string", "maxLength": 64}
		}
		tool := &durable.ToolRegistration{Name: spec.name, Binding: fmt.Sprintf("%q/%q/%q/%q", botID, id, model, revision), Description: spec.description, Parameters: ObjectSchema(spec.required, props), Replay: durable.ReplayUnsafe, Available: current, Callers: []durable.ToolCaller{durable.CallerModel}}
		invoke := func(ctx context.Context, args any, api durable.MediaAPI) (durable.ToolExecutionResult, error) {
			var empty durable.ToolExecutionResult
			if !current(ctx) {
				return empty, harness.ErrMediaDenied
			}
			in, err := a.mediaInput(botID, spec, args)
			if err != nil {
				return empty, err
			}
			out, err := api.Media(ctx, spec.name, ref, in)
			if err != nil {
				return empty, err
			}
			if _, ok := resolve(ctx, ref); !ok {
				return empty, harness.ErrMediaDenied
			}
			text := out.Transcript
			if spec.op != ai.Transcription {
				name, data := "image.png", out.Image.Data
				if spec.op == ai.SpeechSynthesis {
					name, data = "speech.wav", out.Audio.Data
					if len(data) > mediaWAVLimit {
						return empty, errors.New("speech generated but delivery failed: WAV exceeds the 20 MiB Bot upload limit; do not retry")
					}
				}
				file, err := a.config.SaveUpload(botID, name, bytes.NewReader(data))
				if err != nil {
					return empty, errors.New("could not save media upload")
				}
				if !current(ctx) {
					return empty, harness.ErrMediaDenied
				}
				text = file.ID
			}
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}, nil
		}
		tool.Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			return invoke(ctx, args, api)
		}
		if cli.tools != nil {
			cli.tools[tool] = cliMCPTool{tool: ContextJSONTool{description: tool.Description, schema: tool.Parameters}, rich: func(ctx context.Context, source TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
				if source.BotID != botID || source.ConversationID <= 0 || !current(ctx) {
					return durable.ToolExecutionResult{}, harness.ErrMediaDenied
				}
				if err := a.checkProfile(ctx, Ref{BotID: source.BotID, ID: source.ConversationID}); err != nil {
					return durable.ToolExecutionResult{}, harness.ErrMediaDenied
				}
				resource, err := a.toolResources(ctx, source)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				if resource == nil || resource.cli.tools.tools[tool].rich == nil {
					return durable.ToolExecutionResult{}, harness.ErrMediaDenied
				}
				return invoke(ctx, args, cliMedia{resource.harness, durable.ConversationID(source.ConversationID)})
			}}
		}
		ext.Tools = append(ext.Tools, tool)
	}
	if len(grants) == 0 {
		return nil, nil, nil
	}
	if images != nil {
		ext.Wraps = []durable.Wrap{durable.ToolWrap{Tool: "__codemode_models.generateImages", Wrap: func(t *durable.ToolRegistration) *durable.ToolRegistration {
			wrapped := *t
			wrapped.Available = func(ctx context.Context) bool {
				return slices.ContainsFunc(imageChecks, func(check func(context.Context) bool) bool { return check(ctx) })
			}
			return &wrapped
		}}}
	}
	return ext, images, func(ctx context.Context, _ durable.ConversationID, _ durable.TaskID, ref durable.ModelRef, op ai.Operation) (ai.ProviderConfig, bool) {
		if grant := grants[op]; grant != nil {
			return grant(ctx, ref)
		}
		return ai.ProviderConfig{}, false
	}
}

type cliMedia struct {
	h  harness.Harness
	id durable.ConversationID
}

// The CLI bridge assigns a fresh operation key to each explicit call. It never
// resumes a provider request. Charge reported usage to the source conversation.
func (c cliMedia) Media(ctx context.Context, _ string, ref durable.ModelRef, in durable.MediaInput) (durable.MediaResult, error) {
	conv, err := c.h.Conversation(ctx, c.id)
	if err != nil || conv == nil {
		return durable.MediaResult{}, harness.ErrMediaDenied
	}
	out, callErr := c.h.MediaForConversation(ctx, c.id, ref, in)
	if out.Usage != nil {
		_, err = conv.Commit(context.WithoutCancel(ctx), func(tx durable.Tx) (any, error) {
			return nil, harness.RecordUsage(tx, c.id, harness.UsageModels, ref.Provider+"/"+ref.ModelID, *out.Usage)
		})
		if err != nil {
			return durable.MediaResult{}, harness.ErrMediaInterrupted
		}
	}
	return out, callErr
}

func (a *Bots) mediaInput(botID string, spec mediaOperation, raw any) (durable.MediaInput, error) {
	var empty durable.MediaInput
	invalid := errors.New("invalid media arguments or upload")
	obj, err := durable.FromJSONValue[map[string]string](raw)
	if err != nil {
		return empty, invalid
	}
	for key := range obj {
		if spec.op == ai.Transcription && key == "language" {
			continue
		}
		if !slices.Contains(spec.required, key) {
			return empty, invalid
		}
	}
	for _, key := range spec.required {
		if obj[key] == "" {
			return empty, invalid
		}
	}
	if spec.op != ai.Transcription && a.config.SaveUpload == nil {
		return empty, harness.ErrMediaDenied
	}
	in := durable.MediaInput{Operation: spec.op, Text: obj["text"], Voice: obj["voice"], Language: obj["language"]}
	if obj["uploadId"] != "" {
		id, err := uuid.Parse(obj["uploadId"])
		if err != nil || id.String() != obj["uploadId"] || a.config.OpenUpload == nil {
			return empty, invalid
		}
		file, _, err := a.config.OpenUpload(botID, obj["uploadId"])
		if err != nil {
			return empty, invalid
		}
		defer func() { _ = file.Close() }()
		limit := mediaWAVLimit
		if spec.op == ai.ImageEdit {
			limit = 16 << 20
		}
		in.Data, err = io.ReadAll(io.LimitReader(file, int64(limit+1)))
		if err != nil || len(in.Data) == 0 || len(in.Data) > limit || (spec.op == ai.Transcription && !ai.ValidWAV(in.Data)) {
			return empty, invalid
		}
	}
	return in, nil
}
