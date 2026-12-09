package server

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/artifact"
)

// artifactCSP gives a page an opaque origin and blocks its network calls, so a script in an
// Artifact cannot call this API. It does not depend on the session cookie.
const artifactCSP = "sandbox allow-scripts; connect-src 'none'; form-action 'none'"

func artifactModel(botID string, a artifact.Artifact) api.Artifact {
	v := a.Latest()
	return api.Artifact{
		Id: a.ID, Name: a.Name, Version: v.Number, Url: artifact.VersionURL(botID, a.ID, v.Number), Size: v.Size, FileName: v.FileName,
		MimeType: v.MimeType, SessionId: v.SessionID, CreatedAt: a.CreatedAt, ModifiedAt: v.CreatedAt,
	}
}

func (h *handler) ListArtifacts(ctx context.Context, req api.ListArtifactsRequestObject) (api.ListArtifactsResponseObject, error) {
	var filter artifact.Filter
	if req.Params.SessionId != nil {
		filter.SessionID = *req.Params.SessionId
	}
	rows, err := h.Artifacts.List(botID(ctx), filter)
	if err != nil {
		return nil, err
	}
	out := make([]api.Artifact, 0, len(rows))
	for _, a := range rows {
		out = append(out, artifactModel(botID(ctx), a))
	}
	return api.ListArtifacts200JSONResponse{Artifacts: out}, nil
}

func (h *handler) RenameArtifact(ctx context.Context, req api.RenameArtifactRequestObject) (api.RenameArtifactResponseObject, error) {
	a, err := h.Artifacts.Rename(botID(ctx), req.ArtifactId, req.Body.Name)
	if err != nil {
		return nil, err
	}
	return api.RenameArtifact200JSONResponse(artifactModel(botID(ctx), a)), nil
}

func (h *handler) DeleteArtifact(ctx context.Context, req api.DeleteArtifactRequestObject) (api.DeleteArtifactResponseObject, error) {
	if err := h.Artifacts.Delete(botID(ctx), req.ArtifactId); err != nil {
		return nil, err
	}
	return api.DeleteArtifact200JSONResponse{Status: api.OkStatusOk}, nil
}

func (h *handler) ListArtifactVersions(ctx context.Context, req api.ListArtifactVersionsRequestObject) (api.ListArtifactVersionsResponseObject, error) {
	a, err := h.Artifacts.Get(botID(ctx), req.ArtifactId)
	if err != nil {
		return nil, err
	}
	versions := make([]api.ArtifactVersion, 0, len(a.Versions))
	for _, v := range a.Versions {
		versions = append(versions, api.ArtifactVersion{
			Version: v.Number, Url: artifact.VersionURL(botID(ctx), a.ID, v.Number), Size: v.Size, FileName: v.FileName, MimeType: v.MimeType,
			Sha256: v.SHA256, SessionId: v.SessionID, RequestId: v.RequestID, SourcePath: v.Source, CreatedAt: v.CreatedAt,
		})
	}
	return api.ListArtifactVersions200JSONResponse{Artifact: artifactModel(botID(ctx), a), Versions: versions}, nil
}

func (h *handler) AttachArtifactVersion(ctx context.Context, req api.AttachArtifactVersionRequestObject) (api.AttachArtifactVersionResponseObject, error) {
	if req.Version < 1 {
		return nil, artifact.ErrNotFound
	}
	attached, err := h.Artifacts.Attach(botID(ctx), req.ArtifactId, req.Version, botID(ctx), nil)
	if err != nil {
		return nil, err
	}
	return api.AttachArtifactVersion201JSONResponse(attached.Upload), nil
}

func (h *handler) GetLegacyArtifact(ctx context.Context, req api.GetLegacyArtifactRequestObject) (api.GetLegacyArtifactResponseObject, error) {
	_, v, f, err := h.Artifacts.OpenLegacy(botID(ctx), req.ArtifactId)
	if err != nil {
		return nil, err
	}
	body, err := artifactBytes(v, f)
	return api.GetLegacyArtifact200AsteriskResponse{ArtifactBytesAsteriskResponse: body}, err
}

func (h *handler) GetArtifactVersion(ctx context.Context, req api.GetArtifactVersionRequestObject) (api.GetArtifactVersionResponseObject, error) {
	if req.Version < 1 {
		return nil, artifact.ErrNotFound
	}
	_, v, f, err := h.Artifacts.Open(botID(ctx), req.ArtifactId, req.Version)
	if err != nil {
		return nil, err
	}
	body, err := artifactBytes(v, f)
	return api.GetArtifactVersion200AsteriskResponse{ArtifactBytesAsteriskResponse: body}, err
}

func (h *handler) GetLatestArtifactVersion(ctx context.Context, req api.GetLatestArtifactVersionRequestObject) (api.GetLatestArtifactVersionResponseObject, error) {
	_, v, f, err := h.Artifacts.Open(botID(ctx), req.ArtifactId, 0)
	if err != nil {
		return nil, err
	}
	body, err := artifactBytes(v, f)
	return api.GetLatestArtifactVersion200AsteriskResponse{ArtifactBytesAsteriskResponse: body}, err
}

// artifactBytes describes one Version for a response. Only safe raster images are inline. The
// content type comes from the bytes, as a browser detects it.
func artifactBytes(v artifact.Version, f *os.File) (api.ArtifactBytesAsteriskResponse, error) {
	head := make([]byte, 512)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		_ = f.Close()
		return api.ArtifactBytesAsteriskResponse{}, err
	}
	contentType, disposition := "application/octet-stream", "attachment"
	if detected := http.DetectContentType(head[:n]); slices.Contains(inlineTypes, detected) {
		contentType, disposition = detected, "inline"
	}
	disposition = mime.FormatMediaType(disposition, map[string]string{"filename": v.FileName})
	nosniff, csp := "nosniff", artifactCSP
	return api.ArtifactBytesAsteriskResponse{Body: f, ContentType: contentType, ContentLength: v.Size, Headers: api.ArtifactBytesResponseHeaders{
		ContentDisposition: &disposition, XContentTypeOptions: &nosniff, ContentSecurityPolicy: &csp,
	}}, nil
}
