package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/env"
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
		if info.Size > 24*1024*1024 {
			return durable.ToolExecutionResult{}, fmt.Errorf("image exceeds 24 MiB")
		}
		data, err := source.Read(ctx, 0, info.Size)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return prepareImage(data, mime)
	default:
		if strings.HasPrefix(mime, "image/") {
			return durable.ToolExecutionResult{}, fmt.Errorf("unsupported image format %s", mime)
		}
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
	if size > limit {
		if last := bytes.LastIndexByte(data, '\n'); last >= 0 {
			data = data[:last+1]
		} else {
			return textResult(fmt.Sprintf("[Line %d exceeds 50 KiB. Read a smaller byte range with a shell command.]", start+1)), nil
		}
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if start == 0 {
		text = strings.TrimPrefix(text, "\uFEFF")
	}
	if size > limit {
		text += fmt.Sprintf("\n[Output truncated at 50 KiB. Use offset %d to continue.]", start+int64(bytes.Count(data, []byte("\n")))+1)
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

type editAt struct {
	start, end  int
	replacement string
}
type editReplacement struct {
	Old string `json:"oldText"`
	New string `json:"newText"`
}
type editInput struct {
	Path  string            `json:"path"`
	Edits []editReplacement `json:"edits"`
}

// Normalize common model encodings before schema validation. Keep the original call for history.
func prepareEdit(raw any) (any, error) {
	input, ok := raw.(map[string]any)
	if !ok {
		return raw, nil
	}
	args := maps.Clone(input)
	value, provided := args["edits"]
	if text, ok := value.(string); ok {
		value = nil
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			return nil, fmt.Errorf("parse edits: %w", err)
		}
	}
	if edit, ok := value.(map[string]any); ok {
		value = []any{edit}
	}
	if provided {
		args["edits"] = value
	}
	old, hasOld := args["oldText"].(string)
	next, hasNew := args["newText"].(string)
	if hasOld && hasNew {
		edits, ok := value.([]any)
		if provided && !ok {
			return nil, fmt.Errorf("expected an edit or list of edits")
		}
		args["edits"] = append(slices.Clone(edits), map[string]any{"oldText": old, "newText": next})
		delete(args, "oldText")
		delete(args, "newText")
	}
	return args, nil
}

func CreateEditTool() *durable.ToolRegistration {
	tool := register("edit", "Replace exact, unique text in a file. Edits must not overlap.", map[string]any{
		"path": textProperty("File path."),
		"edits": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{
			"type": "object", "required": []string{"oldText", "newText"}, "additionalProperties": false,
			"properties": map[string]any{"oldText": map[string]any{"type": "string", "minLength": 1}, "newText": textProperty("Replacement text.")},
		}},
	}, []string{"path", "edits"}, durable.ReplayUnsafe, edit)
	tool.PrepareArguments = prepareEdit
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
	if len(input.Edits) == 0 {
		return durable.ToolExecutionResult{}, fmt.Errorf("no edits")
	}
	crlf := strings.Contains(original, "\r\n") && !strings.Contains(strings.ReplaceAll(original, "\r\n", ""), "\n")
	changes := make([]editAt, 0, len(input.Edits))
	for _, edit := range input.Edits {
		if crlf {
			edit.Old = strings.ReplaceAll(strings.ReplaceAll(edit.Old, "\r\n", "\n"), "\n", "\r\n")
			edit.New = strings.ReplaceAll(strings.ReplaceAll(edit.New, "\r\n", "\n"), "\n", "\r\n")
		}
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
	if original == next.String() {
		return durable.ToolExecutionResult{}, fmt.Errorf("edits did not change %s", input.Path)
	}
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
	patch, line := editPatch(input.Path, original, next.String(), changes)
	summary := fmt.Sprintf("Applied %d edits to %s.", len(changes), input.Path)
	if patch == "" {
		summary += " Large diff omitted."
	}
	result := textResult(summary)
	result.HasDetails = true
	result.Details = map[string]any{"patch": patch, "diff": patch, "firstChangedLine": line}
	return result, nil
}

func imageResult(data []byte, mime string) durable.ToolExecutionResult {
	return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.ImageContent{
		Data: base64.StdEncoding.EncodeToString(data), MimeType: mime,
	}}}
}

const editPreviewLimit = 32 << 10

// Split at complete unchanged lines between edits. Offsets refer to the original file.
func editPatch(path, before, after string, changes []editAt) (string, int) {
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
	first, oldLine, newLine := 0, 1, 1
	oldStart, newStart, delta := 0, 0, 0
	for i, change := range changes {
		delta += len(change.replacement) - (change.end - change.start)
		end := len(before)
		if i+1 < len(changes) {
			gap := before[change.end:changes[i+1].start]
			newline := strings.IndexByte(gap, '\n')
			if newline < 0 || !strings.Contains(gap[newline+1:], "\n") {
				continue
			}
			end = change.end + newline + 1
		}
		oldPart, newPart := before[oldStart:end], after[newStart:end+delta]
		if oldPart != newPart {
			line, ok := writeEditHunk(&b, oldPart, newPart, oldLine, newLine)
			if first == 0 {
				first = line
			}
			if !ok {
				return "", first
			}
		}
		oldLine += strings.Count(oldPart, "\n")
		newLine += strings.Count(newPart, "\n")
		oldStart, newStart = end, end+delta
	}
	return b.String(), first
}

func writeEditHunk(b *strings.Builder, before, after string, oldLine, newLine int) (int, bool) {
	for len(before) > 0 && len(after) > 0 {
		i, j := strings.IndexByte(before, '\n'), strings.IndexByte(after, '\n')
		if i < 0 || i != j || before[:i] != after[:j] {
			break
		}
		before, after = before[i+1:], after[j+1:]
		oldLine++
		newLine++
	}
	for len(before) > 0 && len(after) > 0 {
		i := strings.LastIndexByte(before[:len(before)-1], '\n') + 1
		j := strings.LastIndexByte(after[:len(after)-1], '\n') + 1
		if before[i:] != after[j:] {
			break
		}
		before, after = before[:i], after[:j]
	}
	if b.Len()+len(before)+len(after) > editPreviewLimit {
		return oldLine, false
	}
	span := func(line int, s string) string {
		n := strings.Count(s, "\n")
		if s != "" && !strings.HasSuffix(s, "\n") {
			n++
		}
		if n == 0 {
			return fmt.Sprintf("%d,0", line-1)
		}
		return fmt.Sprintf("%d,%d", line, n)
	}
	fmt.Fprintf(b, "@@ -%s +%s @@\n", span(oldLine, before), span(newLine, after))
	write := func(sign byte, s string) {
		for part := range strings.Lines(s) {
			b.WriteByte(sign)
			b.WriteString(strings.ReplaceAll(part, "\r\n", "\n"))
			if !strings.HasSuffix(part, "\n") {
				b.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	write('-', before)
	write('+', after)
	return oldLine, b.Len() <= editPreviewLimit
}
