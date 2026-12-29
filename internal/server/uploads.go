package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/upload"
)

func (h *handler) uploads(ctx context.Context) *upload.Store {
	return upload.New(bot.Home(h.DataDir, botID(ctx)))
}

func resolveAttachments(store *upload.Store, ids []string) ([]engine.Attachment, error) {
	if len(ids) > 10 {
		return nil, errors.Join(errInvalid, errors.New("at most 10 attachments are allowed"))
	}
	var attachments []engine.Attachment
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return nil, errors.Join(errInvalid, fmt.Errorf("the attachment %q is listed twice", id))
		}
		a, err := store.Get(id)
		if errors.Is(err, upload.ErrNotFound) {
			return nil, errors.Join(errInvalid, fmt.Errorf("no upload %q; upload the file again", id))
		}
		if err != nil {
			return nil, err
		}
		attachments = append(attachments, a)
	}
	return attachments, nil
}

// CreateUpload stores the first part named file. The browser sends the file's base name.
func (h *handler) CreateUpload(ctx context.Context, req api.CreateUploadRequestObject) (api.CreateUploadResponseObject, error) {
	return receiveUpload(req, func(name string, body io.Reader) (engine.Attachment, error) {
		var a engine.Attachment
		err := h.Sessions.WithBotIO(ctx, botID(ctx), func() error {
			var saveErr error
			a, saveErr = h.uploads(ctx).Save(name, body)
			return saveErr
		})
		return a, err
	})
}

func receiveUpload(req api.CreateUploadRequestObject, save func(string, io.Reader) (engine.Attachment, error)) (api.CreateUploadResponseObject, error) {
	for {
		part, err := req.Body.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, errors.Join(errInvalid, errors.New("the request has no file"))
		}
		if err != nil {
			return nil, uploadError(err)
		}
		if part.FormName() != "file" {
			continue
		}
		// Part.FileName drops the directories of the name; the raw parameter shows them, so a name
		// with a path is refused, not changed.
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			return nil, errors.Join(errInvalid, err)
		}
		a, err := save(params["filename"], part)
		if err != nil {
			return nil, uploadError(err)
		}
		return api.CreateUpload201JSONResponse(a), nil
	}
}

// uploadError reports a body that is larger than the server reads as a file that is too large.
func uploadError(err error) error {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return upload.ErrTooLarge
	}
	return err
}

// Images that browsers show inline. Other types, SVG too, can run scripts in a browser, so they come
// only as downloads.
var inlineTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

func (h *handler) GetUpload(ctx context.Context, req api.GetUploadRequestObject) (api.GetUploadResponseObject, error) {
	return downloadUpload(h.uploads(ctx), req.UploadId)
}

func downloadUpload(store *upload.Store, id string) (api.GetUploadResponseObject, error) {
	f, a, err := store.Open(id)
	if err != nil {
		return nil, err
	}
	contentType, disposition := "application/octet-stream", "attachment"
	if slices.Contains(inlineTypes, a.MimeType) {
		contentType, disposition = a.MimeType, "inline"
	}
	disposition = mime.FormatMediaType(disposition, map[string]string{"filename": a.Name})
	nosniff := "nosniff"
	return api.GetUpload200AsteriskResponse{
		Body: f, ContentType: contentType, ContentLength: a.Size,
		Headers: api.GetUpload200ResponseHeaders{ContentDisposition: &disposition, XContentTypeOptions: &nosniff},
	}, nil
}

func (h *accountHandler) CreateUpload(ctx context.Context, req api.CreateUploadRequestObject) (api.CreateUploadResponseObject, error) {
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	store, err := chat.Uploads(ctx, req.BotId, true)
	if err != nil {
		return nil, err
	}
	return receiveUpload(req, store.Save)
}

func (h *accountHandler) GetUpload(ctx context.Context, req api.GetUploadRequestObject) (api.GetUploadResponseObject, error) {
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	store, err := chat.Uploads(ctx, req.BotId, false)
	if err != nil {
		return nil, err
	}
	return downloadUpload(store, req.UploadId)
}
