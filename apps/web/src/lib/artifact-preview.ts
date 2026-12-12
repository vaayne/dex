import { artifactVersionUrl, isLocalNativeWorkspace } from "./native-host";

export const inlineHtmlLimit = 512 << 10;
export const viewerHtmlLimit = 5 << 20;

// Keep in sync with artifact.PreviewResourceCSP. The embedding document's HTTP
// CSP blocks frame navigations; this policy restricts resources in srcdoc.
export const previewResourceCSP =
  "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; form-action 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'";

export function wrapHtmlArtifact(source: string) {
  return `<!doctype html><head><meta http-equiv="Content-Security-Policy" content="${previewResourceCSP}"></head>${source.replace(/^\uFEFF/, "")}`;
}

export type PreviewFailure = "too_large" | "not_html" | "unavailable";

type PreviewResult = { source: string } | { code: PreviewFailure };

export async function fetchHtmlArtifact(
  url: string,
  limit: number,
  signal: AbortSignal,
): Promise<PreviewResult> {
  if (artifactVersionUrl.exec(url)?.[0] !== url) return { code: "unavailable" };

  const headers = isLocalNativeWorkspace() ? { "X-Dex-Artifact-Preview-Limit": String(limit) } : undefined;

  return readHtmlArtifact(
    await fetch(url, { mode: "same-origin", redirect: "error", signal, headers }),
    limit,
  );
}

export async function readHtmlArtifact(response: Response, limit: number): Promise<PreviewResult> {
  const mime = response.headers.get("content-type")?.split(";", 1)[0]?.trim().toLowerCase();

  const code =
    response.status === 413
      ? "too_large"
      : response.status !== 200 || !response.body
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
  // Preserve the BOM in the raw Source; only the rendered document strips it.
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
