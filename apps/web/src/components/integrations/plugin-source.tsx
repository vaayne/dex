import { useState } from "react";
import type { PluginPackageInput } from "../../api/generated/types.gen";
import { Field, Input } from "../form";
import { Textarea } from "../ui/textarea";
import { PluginEditDialog } from "./plugin-form";

const sourceFile = /\.(ts|js)$/;

export async function readPluginUpload(files: File[]): Promise<PluginPackageInput> {
  const sources = files.flatMap((file) => {
    const path = file.webkitRelativePath ? file.webkitRelativePath.split("/").slice(1).join("/") : file.name;

    return sourceFile.test(path) ? [{ file, path }] : [];
  });

  const folder = files.some((file) => file.webkitRelativePath);
  const entries = folder ? sources.filter(({ path }) => path === "index.ts" || path === "index.js") : sources;
  const entry = entries[0];

  if (entries.length !== 1 || !entry)
    throw new Error(
      folder
        ? "Choose a directory with one index.ts or index.js file at its root."
        : "Choose one TypeScript or JavaScript file.",
    );

  if (sources.length > 128 || sources.reduce((size, { file }) => size + file.size, 0) > 5 * 1024 * 1024)
    throw new Error("Use up to 128 source files and 5 MiB of source code.");

  const decoder = new TextDecoder("utf-8", { fatal: true });

  const source = await Promise.all(
    sources.map(async ({ file, path }) => {
      const bytes = await file.arrayBuffer();

      try {
        return [path, decoder.decode(bytes)] as const;
      } catch (error) {
        throw new Error(`${path} must use UTF-8 encoding.`, { cause: error });
      }
    }),
  );

  return { entry: entry.path, files: Object.fromEntries(source) };
}

const template = `export default definePlugin({
  apiVersion: 2,
  name: "example",
  version: "1.0.0",
  tools: {
    config: { schema: { type: "object" }, secrets: [] },
    definitions: [{
      name: "hello",
      description: "Return a greeting.",
      parameters: { type: "object" },
    }],
  },
  handlers: {
    tools: { hello: () => ({ content: "Hello" }) },
  },
});
`;

export function NewPluginDialog({
  pending,
  reviewing,
  error,
  close,
  review,
}: {
  pending: boolean;
  reviewing: boolean;
  error: unknown;
  close: () => void;
  review: (input: PluginPackageInput) => void;
}) {
  const [filename, setFilename] = useState("example.ts");
  const [content, setContent] = useState(template);
  const entry = filename.trim();

  if (reviewing) return null;

  return (
    <PluginEditDialog
      title="New plugin"
      label="Review plugin"
      pending={pending}
      disabled={!/^[^/\\:]+\.(ts|js)$/.test(entry) || !content.trim()}
      error={error}
      onClose={close}
      onSave={() => review({ entry, files: { [entry]: content } })}
    >
      <Field label="Entry filename" hint="Match the plugin name followed by .ts or .js.">
        {({ id, describedBy }) => (
          <Input
            id={id}
            aria-describedby={describedBy}
            value={filename}
            maxLength={240}
            disabled={pending}
            onChange={(event) => setFilename(event.target.value)}
          />
        )}
      </Field>
      <SourceCodeField content={content} setContent={setContent} disabled={pending} />
    </PluginEditDialog>
  );
}

export function SourceCodeField({
  content,
  setContent,
  disabled,
  readOnly,
}: {
  content: string;
  setContent: (value: string) => void;
  disabled?: boolean;
  readOnly?: boolean;
}) {
  return (
    <Field label="Source code">
      {({ id }) => (
        <Textarea
          id={id}
          rows={12}
          className="font-mono text-sm"
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          value={content}
          disabled={disabled}
          readOnly={readOnly}
          onChange={(event) => setContent(event.target.value)}
        />
      )}
    </Field>
  );
}
