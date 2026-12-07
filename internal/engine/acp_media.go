package engine

import (
	"io"
	"strings"
)

const (
	acpImageLimit  = 8 << 20
	acpImagesLimit = 16 << 20
)

type acpImageContent struct {
	Type     string `json:"type"`
	Data     []byte `json:"data"`
	MimeType string `json:"mimeType"`
}

// acpPromptContent replaces only the staged paths for images sent in this prompt.
// The stored transcript and handoff keep their text and attachment references.
func (a *Bots) acpPromptContent(prompt AcpPrompt, supportsImages bool) []any {
	text := acpTextContent{Type: "text", Text: prompt.Text}
	if !supportsImages || a.config.OpenUpload == nil || len(prompt.Attachments) == 0 {
		return []any{text}
	}
	head, lines := attachedFileList(prompt.Text, prompt.Attachments)
	if lines == nil {
		return []any{text}
	}
	blocks := []any{text}
	paths := lines[:0]
	remaining := acpImagesLimit
	for i, attachment := range prompt.Attachments {
		image := a.acpImage(prompt.BotID, attachment.ID, min(acpImageLimit, remaining))
		if image == nil {
			paths = append(paths, lines[i])
			continue
		}
		remaining -= len(image.Data)
		blocks = append(blocks, *image)
	}
	if len(paths) > 0 {
		text.Text = head + "Attached files:\n" + strings.Join(paths, "\n")
	} else {
		text.Text = strings.TrimRight(head, " \t\r\n")
	}
	if text.Text == "" {
		return blocks[1:]
	}
	blocks[0] = text
	return blocks
}

func (a *Bots) acpImage(botID, id string, limit int) *acpImageContent {
	if limit == 0 {
		return nil
	}
	file, opened, err := a.config.OpenUpload(botID, id)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	switch opened.MimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil
	}
	if opened.Size > int64(limit) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil
	}
	return &acpImageContent{Type: "image", Data: data, MimeType: opened.MimeType}
}
