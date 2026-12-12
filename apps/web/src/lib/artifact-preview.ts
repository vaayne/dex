import { artifactVersionUrl } from "./native-host";

export const inlineHtmlLimit = 512 << 10;
export const viewerHtmlLimit = 5 << 20;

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
