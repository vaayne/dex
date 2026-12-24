import type { PluginPackageInput } from "../../api/generated/types.gen";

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
