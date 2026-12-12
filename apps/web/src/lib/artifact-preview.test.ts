import { expect, test } from "vite-plus/test";
import { htmlArtifactDataUrl, readHtmlArtifact } from "./artifact-preview";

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
