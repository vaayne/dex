import type { PluginList } from "../../api/generated/types.gen";

export function eventCatalog({ builtins, installed }: PluginList) {
  const names = new Set(builtins.map((item) => item.manifest.name));

  return [
    ...builtins.map(({ manifest }) => ({ manifest, builtin: true, disabled: false })),
    ...installed
      .filter((item) => !names.has(item.manifest.name))
      .map(({ manifest, enabled }) => ({ manifest, builtin: false, disabled: !enabled })),
  ].filter((item) => item.manifest.events);
}
