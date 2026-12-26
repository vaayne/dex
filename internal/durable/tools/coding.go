package tools

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/env"
)

type ReadToolInput struct {
	Path   string   `json:"path"`
	Offset *float64 `json:"offset,omitempty"`
	Limit  *float64 `json:"limit,omitempty"`
}

type CodingToolOptions struct {
	Bash *BashToolOptions
	Read *ReadToolOptions
}

type ReadToolOptions struct{}

func CreateCodingTools(options *CodingToolOptions) *durable.Extension {
	if options == nil {
		options = &CodingToolOptions{}
	}
	return &durable.Extension{Name: "coding", Tools: []*durable.ToolRegistration{
		CreateReadTool(options.Read), CreateWriteTool(), CreateEditTool(), CreateBashTool(options.Bash),
	}}
}

func register(name, description string, properties map[string]any, required []string, replay durable.ToolReplay, execute func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error)) *durable.ToolRegistration {
	return &durable.ToolRegistration{
		Name: name, Description: description, Parameters: map[string]any{
			"type": "object", "properties": properties, "required": required, "additionalProperties": false,
		},
		Replay: replay, Execute: execute,
	}
}

func textProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func textResult(text string) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}
}

func environment(api durable.ToolExecutionAPI) (env.ExecutionEnv, error) {
	execution := api.Env()
	if execution == nil {
		return nil, fmt.Errorf("execution environment is unavailable")
	}
	return execution, nil
}

func CreateReadTool(_ *ReadToolOptions) *durable.ToolRegistration {
	return register("read", "Read a text file or an image. Use offset and limit to read part of a text file.", map[string]any{
		"path":   textProperty("File path."),
		"offset": map[string]any{"type": "integer", "minimum": 1, "maximum": durable.MaxID},
		"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": durable.MaxID},
	}, []string{"path"}, durable.ReplaySafe, read)
}

func read(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
	input, err := durable.FromJSONValue[ReadToolInput](raw)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	files, err := environment(api)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	source, err := files.OpenBinaryReader(ctx, input.Path, nil)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	defer source.Close(context.WithoutCancel(ctx))
	info, err := source.Info(ctx)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	head, err := source.Read(ctx, 0, min(info.Size, 512))
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	mime := http.DetectContentType(head)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		if info.Size > 8*1024*1024 {
			return durable.ToolExecutionResult{}, fmt.Errorf("image exceeds 8 MiB")
		}
		data, err := source.Read(ctx, 0, info.Size)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return imageResult(data, mime), nil
	}
	start, end := int64(0), int64(0)
	if input.Offset != nil {
		start = int64(*input.Offset) - 1
	}
	length := int64(2000)
	if input.Limit != nil {
		length = min(length, int64(*input.Limit))
	}
	end = start + length
	if start < 0 || length <= 0 || end > durable.MaxID {
		return durable.ToolExecutionResult{}, fmt.Errorf("invalid line range")
	}
	section, err := source.ScanLines(ctx, env.ScanLinesOptions{StartLine: start, EndLine: &end})
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	if start > section.Newlines || (start > 0 && section.Start >= info.Size) {
		return durable.ToolExecutionResult{}, fmt.Errorf("offset exceeds the file's line count")
	}
	const limit = 50 * 1024
	size := max(int64(0), section.End-section.Start)
	data, err := source.Read(ctx, section.Start, min(size, limit))
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if start == 0 {
		text = strings.TrimPrefix(text, "\uFEFF")
	}
	if size > limit {
		text += "\n[Output truncated at 50 KiB.]"
	} else if end <= section.Newlines {
		text += fmt.Sprintf("\n[Use offset %d to continue.]", end+1)
	}
	return textResult(text), nil
}

type writeInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func CreateWriteTool() *durable.ToolRegistration {
	return register("write", "Write a text file and create missing parent directories.", map[string]any{
		"path": textProperty("File path."), "content": textProperty("Complete new file content."),
	}, []string{"path", "content"}, durable.ReplayUnsafe, func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		input, err := durable.FromJSONValue[writeInput](raw)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		files, err := environment(api)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		target, err := files.AbsolutePath(ctx, input.Path)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		parent, err := files.JoinPath(ctx, []string{target, ".."})
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		if err := files.CreateDir(ctx, parent, &env.CreateDirOptions{Recursive: new(true)}); err != nil {
			return durable.ToolExecutionResult{}, err
		}
		if err := files.WriteFile(ctx, target, input.Content); err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return textResult(fmt.Sprintf("Wrote %d bytes to %s.", len(input.Content), input.Path)), nil
	})
}

type editReplacement struct {
	Old string `json:"oldText"`
	New string `json:"newText"`
}
type editInput struct {
	Path  string            `json:"path"`
	Edits []editReplacement `json:"edits"`
}

func CreateEditTool() *durable.ToolRegistration {
	tool := register("edit", "Replace exact, unique text in a file. Edits must not overlap.", map[string]any{
		"path": textProperty("File path."),
		"edits": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{
			"type": "object", "required": []string{"oldText", "newText"}, "additionalProperties": false,
			"properties": map[string]any{"oldText": map[string]any{"type": "string", "minLength": 1}, "newText": textProperty("Replacement text.")},
		}},
	}, []string{"path", "edits"}, durable.ReplayUnsafe, edit)
	tool.ExecutionMode = durable.ToolSequential
	return tool
}

func edit(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
	input, err := durable.FromJSONValue[editInput](raw)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	files, err := environment(api)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	target, err := files.AbsolutePath(ctx, input.Path)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	original, err := files.ReadTextFile(ctx, target)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	type editAt struct {
		start, end  int
		replacement string
	}
	changes := make([]editAt, 0, len(input.Edits))
	for _, edit := range input.Edits {
		if edit.Old == "" {
			return durable.ToolExecutionResult{}, fmt.Errorf("oldText must be nonempty")
		}
		start := strings.Index(original, edit.Old)
		if start < 0 {
			return durable.ToolExecutionResult{}, fmt.Errorf("oldText was not found in %s", input.Path)
		}
		if strings.Contains(original[start+1:], edit.Old) {
			return durable.ToolExecutionResult{}, fmt.Errorf("oldText occurs more than once in %s", input.Path)
		}
		changes = append(changes, editAt{start: start, end: start + len(edit.Old), replacement: edit.New})
	}
	slices.SortFunc(changes, func(a, b editAt) int { return a.start - b.start })
	var next strings.Builder
	end := 0
	for _, change := range changes {
		if change.start < end {
			return durable.ToolExecutionResult{}, fmt.Errorf("edits overlap in %s", input.Path)
		}
		next.WriteString(original[end:change.start])
		next.WriteString(change.replacement)
		end = change.end
	}
	next.WriteString(original[end:])
	current, err := files.ReadTextFile(ctx, target)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	if current != original {
		return durable.ToolExecutionResult{}, fmt.Errorf("%s changed during edit", input.Path)
	}
	if err := files.WriteFile(ctx, target, next.String()); err != nil {
		return durable.ToolExecutionResult{}, err
	}
	return textResult(fmt.Sprintf("Applied %d edits to %s.", len(changes), input.Path)), nil
}

func imageResult(data []byte, mime string) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.ImageContent{
		Data: base64.StdEncoding.EncodeToString(data), MimeType: mime,
	}}}
}
