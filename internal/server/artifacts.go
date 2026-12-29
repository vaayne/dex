package server

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// artifactCSP gives a page an opaque origin and sets connect-src 'none', so a script in an Artifact
// cannot call this API with fetch, XHR, or WebSocket. It does not depend on the session cookie.
// It does not block scripts, styles, or images from other origins.
const artifactCSP = "sandbox allow-scripts; connect-src 'none'; form-action 'none'"

var inlineByExtension = map[string]string{
	".html": "text/html; charset=utf-8",
	".htm":  "text/html; charset=utf-8",
	".svg":  "image/svg+xml",
}

func artifactModel(a artifact.Artifact) api.Artifact {
	v := a.Latest()
	return api.Artifact{
		Id: a.ID, Name: a.Name, Version: v.Number, Url: artifact.VersionURL(a.ID, v.Number), Size: v.Size, FileName: v.FileName,
		MimeType: v.MimeType, BotId: v.BotID, SessionId: v.SessionID, CreatedAt: a.CreatedAt(), ModifiedAt: v.CreatedAt,
	}
}

func (h *handler) artifactStore(ctx context.Context) (*artifact.Service, error) {
	if user := accountID(ctx); user != "" {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		return chat.Artifacts(), nil
	}
	return h.Artifacts, nil
}

func (h *handler) writeArtifact(ctx context.Context, id string, write func(*artifact.Service) error) error {
	if user := accountID(ctx); user != "" {
		chat, err := h.AccountChat(user)
		if err != nil {
			return err
		}
		return chat.WriteArtifact(ctx, id, write)
	}
	return write(h.Artifacts)
}

func (h *handler) ListArtifacts(ctx context.Context, req api.ListArtifactsRequestObject) (api.ListArtifactsResponseObject, error) {
	store, err := h.artifactStore(ctx)
	if err != nil {
		return nil, err
	}
	var filter artifact.Filter
	if req.Params.BotId != nil {
		filter.BotID = *req.Params.BotId
	}
	if req.Params.SessionId != nil {
		filter.SessionID = *req.Params.SessionId
	}
	var sessionTitles map[int64]string
	if filter.SessionID != 0 && req.Params.IncludeDescendants != nil && *req.Params.IncludeDescendants {
		if user := accountID(ctx); user != "" {
			q := sqlc.New(h.AccountDB)
			bot := filter.BotID
			if bot == "" {
				row, err := q.GetSession(ctx, filter.SessionID)
				if err != nil {
					return nil, err
				}
				bot = row.BotID
			}
			if _, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
				UserID: user, BotID: bot, SessionID: filter.SessionID,
			}); err != nil {
				return nil, err
			}
		}
		sessionTitles, err = h.Sessions.ListDescendantSessions(ctx, filter.BotID, filter.SessionID)
		if err != nil {
			return nil, err
		}
		if len(sessionTitles) == 0 {
			return api.ListArtifacts200JSONResponse{Artifacts: []api.Artifact{}}, nil
		}
		filter.SessionIDs = make(map[int64]bool, len(sessionTitles))
		for id := range sessionTitles {
			filter.SessionIDs[id] = true
		}
	}
	rows, err := store.List(filter)
	if err != nil {
		return nil, err
	}
	out := make([]api.Artifact, 0, len(rows))
	for _, a := range rows {
		m := artifactModel(a)
		if title := strings.TrimSpace(sessionTitles[m.SessionId]); title != "" {
			m.SessionTitle = new(title)
		}
		out = append(out, m)
	}
	return api.ListArtifacts200JSONResponse{Artifacts: out}, nil
}

func (h *handler) RenameArtifact(ctx context.Context, req api.RenameArtifactRequestObject) (api.RenameArtifactResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	var a artifact.Artifact
	err := h.writeArtifact(ctx, req.ArtifactId, func(store *artifact.Service) error {
		var err error
		a, err = store.Rename(req.ArtifactId, req.Body.Name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return api.RenameArtifact200JSONResponse(artifactModel(a)), nil
}

func (h *handler) DeleteArtifact(ctx context.Context, req api.DeleteArtifactRequestObject) (api.DeleteArtifactResponseObject, error) {
	if err := h.writeArtifact(ctx, req.ArtifactId, func(store *artifact.Service) error {
		return store.Delete(req.ArtifactId)
	}); err != nil {
		return nil, err
	}
	return api.DeleteArtifact200JSONResponse{Status: api.OkStatusOk}, nil
}

func (h *handler) ListArtifactVersions(ctx context.Context, req api.ListArtifactVersionsRequestObject) (api.ListArtifactVersionsResponseObject, error) {
	store, err := h.artifactStore(ctx)
	if err != nil {
		return nil, err
	}
	a, err := store.Get(req.ArtifactId)
	if err != nil {
		return nil, err
	}
	versions := make([]api.ArtifactVersion, 0, len(a.Versions))
	for _, v := range a.Versions {
		versions = append(versions, api.ArtifactVersion{
			Version: v.Number, Url: artifact.VersionURL(a.ID, v.Number), Size: v.Size, FileName: v.FileName, MimeType: v.MimeType,
			BotId: v.BotID, SessionId: v.SessionID, RequestId: v.RequestID, SourcePath: v.Source, CreatedAt: v.CreatedAt,
		})
	}
	return api.ListArtifactVersions200JSONResponse{Artifact: artifactModel(a), Versions: versions}, nil
}

func (h *handler) GetLegacyArtifact(ctx context.Context, req api.GetLegacyArtifactRequestObject) (api.GetLegacyArtifactResponseObject, error) {
	store, err := h.artifactStore(ctx)
	if err != nil {
		return nil, err
	}
	v, f, err := store.OpenLegacy(req.BotId, req.ArtifactName)
	if err != nil {
		return nil, err
	}
	body, err := artifactBytes(v, f)
	return api.GetLegacyArtifact200AsteriskResponse{ArtifactBytesAsteriskResponse: body}, err
}

func (h *handler) GetArtifactVersion(ctx context.Context, req api.GetArtifactVersionRequestObject) (api.GetArtifactVersionResponseObject, error) {
	store, err := h.artifactStore(ctx)
	if err != nil {
		return nil, err
	}
	v, f, err := store.Open(req.ArtifactId, req.Version)
	if err != nil {
		return nil, err
	}
	body, err := artifactBytes(v, f)
	return api.GetArtifactVersion200AsteriskResponse{ArtifactBytesAsteriskResponse: body}, err
}

// artifactBytes describes one Version for a response. Safe raster images and PDFs are inline,
// with the type that a browser detects from the bytes. HTML and SVG are inline by the stored
// file extension. The CSP sandbox and nosniff headers on every response keep their scripts
// from the Dex API.
func artifactBytes(v artifact.Version, f *os.File) (api.ArtifactBytesAsteriskResponse, error) {
	head := make([]byte, 512)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		_ = f.Close()
		return api.ArtifactBytesAsteriskResponse{}, err
	}
	contentType, disposition := "application/octet-stream", "attachment"
	if detected := http.DetectContentType(head[:n]); slices.Contains(inlineTypes, detected) || detected == "application/pdf" {
		contentType, disposition = detected, "inline"
	} else if t, ok := inlineByExtension[strings.ToLower(filepath.Ext(v.FileName))]; ok {
		contentType, disposition = t, "inline"
	}
	disposition = mime.FormatMediaType(disposition, map[string]string{"filename": v.FileName})
	nosniff, csp := "nosniff", artifactCSP
	return api.ArtifactBytesAsteriskResponse{Body: f, ContentType: contentType, ContentLength: v.Size, Headers: api.ArtifactBytesResponseHeaders{
		ContentDisposition: &disposition, XContentTypeOptions: &nosniff, ContentSecurityPolicy: &csp,
	}}, nil
}
