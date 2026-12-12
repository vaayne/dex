import type { AddressInfo } from "node:net";
import { createServer } from "node:http";
import { once } from "node:events";
import { expect, test } from "vite-plus/test";
import { htmlArtifactDataUrl, readHtmlArtifact } from "./artifact-preview";

test("a viewer can open exact UTF-8 source but cannot preview partial, mislabeled, or oversized bytes", async () => {
  // Given a server that returns several types of artifact responses.
  const html = "\uFEFF<!doctype html><p>茶</p>";

  const cancelled = Promise.withResolvers<void>();

  const server = createServer((req, res) => {
    const type = req.url === "/png" ? "image/png" : "Text/HTML; charset=utf-8";
    res.writeHead(req.url === "/partial" ? 206 : 200, {
      "Content-Type": type,
    });

    if (req.url === "/large") {
      res.once("close", () => cancelled.resolve());
      // Do not finish this response. The preview must stop without EOF.
      res.write("茶".repeat(64));
    } else {
      res.end(html);
    }
  });

  server.listen(0, "127.0.0.1");
  await once(server, "listening");

  try {
    // SAFETY: A listening server bound with a numeric TCP port returns AddressInfo.
    const address = server.address() as AddressInfo;

    const open = async (path: string) =>
      readHtmlArtifact(await fetch(`http://127.0.0.1:${address.port}${path}`), 64);

    // When a complete HTML response fits the limit, then its raw Source is preserved.
    await expect(open("/html")).resolves.toEqual({ source: html });

    // Other responses cannot be handed to an iframe.
    await expect(open("/partial")).resolves.toEqual({ code: "unavailable" });
    await expect(open("/png")).resolves.toEqual({ code: "not_html" });
    await expect(open("/large")).resolves.toEqual({ code: "too_large" });
    await cancelled.promise;
  } finally {
    server.close();
    server.closeAllConnections();
  }
});

test("an Apple frame data URL preserves exact UTF-8 across encoding chunks", async () => {
  const source = `\uFEFF<!doctype html><p>${"中文🫖".repeat(8_193)}</p>`;
  const url = htmlArtifactDataUrl(source);

  expect(url).toMatch(/^data:text\/html;charset=utf-8;base64,[A-Za-z0-9+/]+=*$/);
  const response = await fetch(url);

  expect(response.headers.get("content-type")).toBe("text/html;charset=utf-8");
  expect(new Uint8Array(await response.arrayBuffer())).toEqual(new TextEncoder().encode(source));
});
