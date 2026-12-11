import { ChevronDown } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { artifactVersionUrl } from "../../lib/native-host";
import type { VersionRef } from "../../lib/tools";
import { AppleHtmlPreviewSlot, closeAppleHtmlPreview } from "./apple-html-preview-slot";
import { Button } from "../ui/button";

const byteLimit = 512 * 1024;

// Bound each fromCharCode call independently of the stream's chunk size.
const encodeChunkSize = 8192;

type Preview = { src: string } | { message: string };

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
  const parts: string[] = [];
  let bytes = 0;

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

      for (let offset = 0; offset < chunk.value.length; offset += encodeChunkSize) {
        parts.push(String.fromCharCode(...chunk.value.subarray(offset, offset + encodeChunkSize)));
      }
    }
  } finally {
    reader.releaseLock();
  }

  // Preserve the original bytes. A data document has no Dex origin or base URL.
  return { src: `data:text/html;charset=utf-8;base64,${btoa(parts.join(""))}` };
}

function PreviewFrame({ url }: { url: string }) {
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

  if (result && "src" in result)
    return (
      <iframe
        className="h-80 w-full rounded-md border border-border bg-card"
        title="HTML preview"
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        src={result.src}
      />
    );

  return (
    <p role="status" className="text-xs text-muted-foreground">
      {result?.message ?? "Loading HTML preview…"}
    </p>
  );
}

export function HtmlVersionPreview({ url, nativeVersion }: { url: string; nativeVersion?: VersionRef }) {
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
        aria-describedby={`${id}-warning`}
        onClick={() => {
          if (!open && nativeVersion) closeAppleHtmlPreview();
          setOpen(!open);
        }}
      >
        <ChevronDown aria-hidden className={open ? "rotate-180" : undefined} />
        {open ? "Hide HTML preview" : "Preview HTML"}
      </Button>
      <p id={`${id}-warning`} className="text-xs text-muted-foreground">
        This preview runs code and can access the network. Data requests follow the other site's CORS policy.
      </p>
      <div id={id} hidden={!open}>
        {open ? (
          nativeVersion ? (
            <AppleHtmlPreviewSlot key={url} version={nativeVersion} onClose={() => setOpen(false)} />
          ) : (
            <PreviewFrame key={url} url={url} />
          )
        ) : null}
      </div>
    </div>
  );
}
