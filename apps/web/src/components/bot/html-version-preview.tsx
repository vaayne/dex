import { ChevronDown } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { artifactVersionUrl } from "../../lib/native-host";
import { Button } from "../ui/button";

const byteLimit = 512 * 1024;
const htmlNamespace = "http://www.w3.org/1999/xhtml";

const passiveTags = new Set(
  "article section main header footer div span h1 h2 h3 h4 h5 h6 p br hr blockquote pre code kbd strong em b i u s small sub sup mark ul ol li dl dt dd table caption thead tbody tfoot tr th td".split(
    " ",
  ),
);

function projectHtml(html: string) {
  // Parse into inert template contents. Never adopt, clone, or mount those nodes.
  const source = document.createElement("template");
  source.innerHTML = html;
  const output = document.createElement("div");

  function appendChildren(parent: Node, target: HTMLElement, depth: number) {
    if (depth > 64) throw new Error("HTML preview is nested too deeply");

    for (const child of parent.childNodes) {
      if (child.nodeType === Node.TEXT_NODE) {
        target.append(document.createTextNode(child.nodeValue ?? ""));
      } else if (child instanceof Element && child.namespaceURI === htmlNamespace) {
        const tag = child.localName === "a" ? "span" : child.localName;

        // Drop unrecognized subtrees entirely; copy no attributes, including URL and style attributes.
        if (!passiveTags.has(tag)) continue;
        const element = document.createElement(tag);
        appendChildren(child, element, depth + 1);
        target.append(element);
      }
    }
  }

  appendChildren(source.content, output, 0);

  // Only browser-serialized, freshly created passive elements and text follow this fixed head.
  return `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; base-uri 'none'; form-action 'none'"><meta name="color-scheme" content="light dark"><title>Static HTML preview</title></head><body>${output.innerHTML}</body></html>`;
}

type Preview = { srcDoc: string } | { message: string };

async function loadPreview(url: string, signal: AbortSignal): Promise<Preview> {
  if (artifactVersionUrl.exec(url)?.[0] !== url) throw new Error("Expected a fixed Artifact Version path");

  const response = await fetch(new URL(url, window.location.origin), {
    mode: "same-origin",
    redirect: "error",
    signal,
  });

  const mime = response.headers.get("content-type")?.split(";", 1)[0]?.trim().toLowerCase();

  if (!response.ok || mime !== "text/html" || !response.body) {
    await response.body?.cancel();
    throw new Error("Expected an HTML response");
  }

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let bytes = 0;
  let html = "";

  try {
    for (;;) {
      // Read in order and stop the stream at the byte limit.
      // eslint-disable-next-line no-await-in-loop
      const chunk = await reader.read();

      if (chunk.done) break;
      bytes += chunk.value.byteLength;

      if (bytes > byteLimit) {
        // eslint-disable-next-line no-await-in-loop
        await reader.cancel();

        return { message: "This file is too large to preview here. Open or download it instead." };
      }

      html += decoder.decode(chunk.value, { stream: true });
    }
  } finally {
    reader.releaseLock();
  }

  return { srcDoc: projectHtml(html + decoder.decode()) };
}

function StaticPreview({ url }: { url: string }) {
  const [result, setResult] = useState<Preview>();

  useEffect(() => {
    const controller = new AbortController();

    void loadPreview(url, controller.signal).then(
      (preview) => {
        if (!controller.signal.aborted) setResult(preview);
      },
      () => {
        if (!controller.signal.aborted)
          setResult({ message: "Could not preview this file. Open or download it instead." });
      },
    );

    return () => controller.abort();
  }, [url]);

  if (result && "srcDoc" in result)
    return (
      <iframe
        className="h-80 w-full rounded-md border border-border bg-card"
        title="Static HTML preview"
        sandbox=""
        referrerPolicy="no-referrer"
        srcDoc={result.srcDoc}
      />
    );

  return (
    <p role="status" className="text-xs text-muted-foreground">
      {result?.message ?? "Loading HTML preview…"}
    </p>
  );
}

export function HtmlVersionPreview({ url }: { url: string }) {
  const [open, setOpen] = useState(false);
  const id = useId();

  return (
    <div className="min-w-0 space-y-2 border-t border-border pt-1.5">
      <Button
        size="sm"
        variant="ghost"
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen(!open)}
      >
        <ChevronDown aria-hidden className={open ? "rotate-180" : undefined} />
        {open ? "Hide HTML preview" : "Preview HTML"}
      </Button>
      <div id={id} className="space-y-2" hidden={!open}>
        {open ? (
          <>
            <p className="text-xs text-muted-foreground">
              Static preview · Basic formatting and tables. No original styles, scripts, images, or active
              links.
            </p>
            <StaticPreview key={url} url={url} />
          </>
        ) : null}
      </div>
    </div>
  );
}
