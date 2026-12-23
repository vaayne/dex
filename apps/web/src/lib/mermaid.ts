export type MermaidRenderResult = { ok: true; svg: string } | { ok: false };

export type MermaidRenderer = (source: string, dark: boolean) => Promise<MermaidRenderResult>;

let renderSequence = 0;
let renderQueue: Promise<void> = Promise.resolve();
let initializedConfigKey = "";

function enqueue<T>(task: () => Promise<T>): Promise<T> {
  const run = renderQueue.then(task, task);

  renderQueue = run.then(
    () => undefined,
    () => undefined,
  );

  return run;
}

function diagramFontFamily(): string {
  const value = globalThis
    .getComputedStyle?.(document.documentElement)
    .getPropertyValue("--font-sans")
    .trim();

  return value || "sans-serif";
}

export async function renderMermaid(source: string, dark: boolean): Promise<MermaidRenderResult> {
  const trimmed = source.trim();

  if (!trimmed || !globalThis.document) return { ok: false };

  return enqueue(async () => {
    const id = `dex-mermaid-${++renderSequence}`;

    try {
      const { default: mermaid } = await import("mermaid");
      const fontFamily = diagramFontFamily();
      const configKey = `${dark ? "dark" : "default"}:${fontFamily}`;

      if (initializedConfigKey !== configKey) {
        mermaid.initialize({
          startOnLoad: false,
          securityLevel: "strict",
          suppressErrorRendering: true,
          theme: dark ? "dark" : "default",
          fontFamily,
          flowchart: { useMaxWidth: false },
          sequence: { useMaxWidth: false },
          gantt: { useMaxWidth: false },
          journey: { useMaxWidth: false },
          class: { useMaxWidth: false },
          state: { useMaxWidth: false },
          er: { useMaxWidth: false },
          gitGraph: { useMaxWidth: false },
          pie: { useMaxWidth: false },
          timeline: { useMaxWidth: false },
          mindmap: { useMaxWidth: false },
        });
        initializedConfigKey = configKey;
      }

      const { svg } = await mermaid.render(id, trimmed);

      if (!svg.trim()) return { ok: false };

      return { ok: true, svg };
    } catch {
      return { ok: false };
    } finally {
      document.getElementById(`d${id}`)?.remove();
    }
  });
}
