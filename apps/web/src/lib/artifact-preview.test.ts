import { expect, test } from "vite-plus/test";
import { artifactPreviewKind, htmlArtifactDataUrl, readHtmlArtifact } from "./artifact-preview";

test("preview preserves exact UTF-8 and rejects partial or mislabeled HTML", async () => {
  const source = "\uFEFF<!doctype html><p>茶</p>";

  const open = (status: number, type = "Text/HTML; charset=utf-8") =>
    readHtmlArtifact(new Response(source, { status, headers: { "Content-Type": type } }), 64);

  await expect(open(200)).resolves.toEqual({ source });
  await expect(open(206)).resolves.toEqual({ code: "unavailable" });
  await expect(open(200, "image/png")).resolves.toEqual({ code: "not_html" });
});

test("an oversized preview cancels the stream without waiting for EOF", async () => {
  let cancelled = false;

  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(new Uint8Array(65));
    },
    cancel() {
      cancelled = true;
    },
  });

  const response = new Response(body, { headers: { "Content-Type": "text/html" } });

  await expect(readHtmlArtifact(response, 64)).resolves.toEqual({ code: "too_large" });
  expect(cancelled).toBe(true);
});

test("an Apple frame data URL preserves exact UTF-8 across encoding chunks", async () => {
  const source = `\uFEFF<!doctype html><p>${"中文🫖".repeat(8_193)}</p>`;
  const url = htmlArtifactDataUrl(source);

  const response = await fetch(url);

  expect(response.headers.get("content-type")).toBe("text/html;charset=utf-8");
  expect(new Uint8Array(await response.arrayBuffer())).toEqual(new TextEncoder().encode(source));
});

test("Given artifact file names and types, preview kinds cover the shared previewable set only", () => {
  expect(artifactPreviewKind("report.html", "text/html")).toBe("html");
  expect(artifactPreviewKind("report.htm", "")).toBe("html");
  expect(artifactPreviewKind("notes.md", "text/markdown")).toBe("markdown");
  expect(artifactPreviewKind("shot.png", "image/png")).toBe("image");
  expect(artifactPreviewKind("anim.gif", "")).toBe("image");
  expect(artifactPreviewKind("vector.svg", "image/svg+xml")).toBe("image");
  expect(artifactPreviewKind("form.pdf", "application/pdf")).toBe("pdf");
  expect(artifactPreviewKind("form.PDF", "application/octet-stream")).toBe("pdf");
  expect(artifactPreviewKind("form.bin", "application/pdf")).toBe("pdf");
  expect(artifactPreviewKind("data.json", "application/json")).toBe("text");
  expect(artifactPreviewKind("main.go", "")).toBe("text");
  expect(artifactPreviewKind("screen.ui.json", "application/json")).toBe("spec");
  expect(artifactPreviewKind("archive.zip", "application/zip")).toBeUndefined();
  expect(artifactPreviewKind("bundle.tar.gz", "application/gzip")).toBeUndefined();
  expect(artifactPreviewKind("", "")).toBeUndefined();
});
