package engine

import (
	"io"
	"strings"
)

const (
	cliImageLimit  = 8 << 20
	cliImagesLimit = 16 << 20
)

type cliImageContent struct {
	Data     []byte
	MimeType string
}

// cliPromptContent replaces staged image paths with filenames and ordered images.
// The stored transcript and handoff keep their text and attachment references.
func (a *Bots) cliPromptContent(text string, request CLIRequest, supportsImages bool) (string, []cliImageContent) {
	if !supportsImages || a.config.OpenUpload == nil || len(request.Attachments) == 0 {
		return text, nil
	}
	head, lines := attachedFileList(text, request.Attachments)
	if lines == nil {
		return text, nil
	}
	var images []cliImageContent
	paths := lines[:0]
	var labels []string
	remaining := cliImagesLimit
	for i, attachment := range request.Attachments {
		image := a.cliImage(request.Ref.BotID, attachment.ID, min(cliImageLimit, remaining))
		if image == nil {
			paths = append(paths, lines[i])
			continue
		}
		remaining -= len(image.Data)
		images = append(images, *image)
		labels = append(labels, "- "+attachment.Name)
	}
	if len(labels) == 0 {
		return text, images
	}
	if len(paths) > 0 {
		text = head + "Attached files:\n" + strings.Join(paths, "\n")
	} else {
		text = strings.TrimRight(head, " \t\r\n")
	}
	if text != "" {
		text += "\n\n"
	}
	text += "Attached images:\n" + strings.Join(labels, "\n")
	return text, images
}

func (a *Bots) cliImage(botID, id string, limit int) *cliImageContent {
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
	return &cliImageContent{Data: data, MimeType: opened.MimeType}
}
