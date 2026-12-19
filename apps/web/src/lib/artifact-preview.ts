import { listArtifacts, listArtifactVersions } from "../api/generated/sdk.gen";
import { artifactVersionUrl, type ArtifactLinkTarget } from "./native-host";

export type ArtifactPreviewRoute = { artifactId: string; version: number };

/**
 * Decides where an Artifact link click goes, in the shared Web layer every platform renders:
 * a previewable Version opens the Artifacts viewer route (which renders it in place and keeps
 * its Download action); an unpreviewable or unknown target returns undefined so the caller
 * keeps the download behavior. A failed lookup for a fixed Version still opens the viewer,
 * which reports the failure and retains Download.
 */
export async function resolveArtifactPreview(
  target: ArtifactLinkTarget,
): Promise<ArtifactPreviewRoute | undefined> {
  try {
    if (target.kind === "version") {
      const { data } = await listArtifactVersions({
        path: { artifactId: target.artifactId },
        throwOnError: true,
      });

      const entry = data.versions.find((version) => version.version === target.version);

      return entry && artifactPreviewKind(entry.fileName, entry.mimeType)
        ? { artifactId: target.artifactId, version: target.version }
        : undefined;
    }

    const { data } = await listArtifacts({ query: { botId: target.botId }, throwOnError: true });

    const artifact = data.artifacts.find(
      (item) => item.fileName === target.name || item.name === target.name,
    );

    return artifact && artifactPreviewKind(artifact.fileName, artifact.mimeType)
      ? { artifactId: artifact.id, version: artifact.version }
      : undefined;
  } catch {
    return target.kind === "version" ? { artifactId: target.artifactId, version: target.version } : undefined;
  }
}

export const inlineHtmlLimit = 512 << 10;
export const viewerHtmlLimit = 5 << 20;

export const artifactMarkdownPattern = /\.(md|mdown|markdown)$/i;
export const artifactImagePattern = /\.(png|jpe?g|gif|webp|svg)$/i;
export const artifactUiSpecPattern = /\.ui\.json$/i;
export const artifactTextPattern = /\.(txt|json|csv|log|ya?ml|toml|xml|css|js|ts|tsx|jsx|go|py|sh|sql|rs)$/i;
export const artifactHtmlPattern = /\.html?$/i;
export const artifactPdfPattern = /\.pdf$/i;

export type ArtifactPreviewKind = "html" | "markdown" | "image" | "pdf" | "text" | "spec";

/**
 * The one previewability decision shared by Web and every embedded native shell (macOS, iOS,
 * iPadOS, Android), which all render this same Web UI. A kind means the Artifacts viewer can
 * render the Version in place; undefined means the caller keeps the download behavior.
 */
export function artifactPreviewKind(fileName: string, mimeType?: string): ArtifactPreviewKind | undefined {
  const mime = mimeType?.split(";", 1)[0]?.trim().toLowerCase() ?? "";

  if (artifactUiSpecPattern.test(fileName)) return "spec";

  if (mime === "application/pdf" || artifactPdfPattern.test(fileName)) return "pdf";

  if (artifactHtmlPattern.test(fileName) || mime === "text/html") return "html";

  if (artifactMarkdownPattern.test(fileName) || mime === "text/markdown" || mime === "text/x-markdown")
    return "markdown";

  if (artifactImagePattern.test(fileName) || mime.startsWith("image/")) return "image";

  if (
    artifactTextPattern.test(fileName) ||
    mime.startsWith("text/") ||
    mime === "application/json" ||
    mime === "application/xml"
  )
    return "text";

  return undefined;
}

/** WebKit mobile frames use the same bounded UTF-8 bytes as Source. */
export function htmlArtifactDataUrl(source: string) {
  const bytes = new TextEncoder().encode(source);
  const parts: string[] = [];
  // Limit function argument count, including on older WebKit. Each part except
  // the last contains a multiple of three bytes, so Base64 padding is final only.
  const chunkSize = 24 * 1024;

  for (let offset = 0; offset < bytes.length; offset += chunkSize) {
    parts.push(btoa(String.fromCharCode(...bytes.subarray(offset, offset + chunkSize))));
  }

  return `data:text/html;charset=utf-8;base64,${parts.join("")}`;
}

export type PreviewFailure = "too_large" | "not_html" | "unavailable";

type PreviewResult = { source: string } | { code: PreviewFailure };

export async function fetchHtmlArtifact(
  url: string,
  limit: number,
  signal: AbortSignal,
): Promise<PreviewResult> {
  if (artifactVersionUrl.exec(url)?.[0] !== url) return { code: "unavailable" };

  return readHtmlArtifact(await fetch(url, { mode: "same-origin", redirect: "error", signal }), limit);
}

export async function readHtmlArtifact(response: Response, limit: number): Promise<PreviewResult> {
  const mime = response.headers.get("content-type")?.split(";", 1)[0]?.trim().toLowerCase();

  const code =
    response.status !== 200 || !response.body
      ? "unavailable"
      : mime !== "text/html"
        ? "not_html"
        : Number(response.headers.get("content-length")) > limit
          ? "too_large"
          : undefined;

  if (code) {
    await response.body?.cancel();

    return { code };
  }

  const reader = response.body!.getReader();
  // Preserve the BOM in the raw Source.
  const utf8 = new TextDecoder("utf-8", { ignoreBOM: true });
  const parts: string[] = [];
  let bytes = 0;

  try {
    for (;;) {
      // eslint-disable-next-line no-await-in-loop
      const chunk = await reader.read();

      if (chunk.done) break;
      bytes += chunk.value.byteLength;

      if (bytes > limit) {
        // eslint-disable-next-line no-await-in-loop
        await reader.cancel();

        return { code: "too_large" };
      }

      parts.push(utf8.decode(chunk.value, { stream: true }));
    }

    parts.push(utf8.decode());

    return { source: parts.join("") };
  } finally {
    reader.releaseLock();
  }
}
