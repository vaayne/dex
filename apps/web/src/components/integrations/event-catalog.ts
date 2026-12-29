import type { PluginList, PluginPackageView } from "../../api/generated/types.gen";

export function eventCatalog({ builtins, installed }: PluginList) {
  const names = new Set(builtins.map((item) => item.manifest.name));

  return [
    ...builtins.map(({ manifest }) => ({ manifest, builtin: true, disabled: false })),
    ...installed
      .filter((item) => !names.has(item.manifest.name))
      .map(({ manifest, enabled }) => ({ manifest, builtin: false, disabled: !enabled })),
  ].filter((item) => item.manifest.events);
}

// Account runtimes expose only the built-in signed webhook. Host plugin
// discovery is unavailable for enrolled users.
export const accountWebhook: PluginPackageView & { builtin: boolean; disabled: boolean; enabled: boolean } = {
  manifest: {
    apiVersion: 2,
    name: "webhook",
    version: "2.0.0",
    events: {
      config: { schema: { type: "object", additionalProperties: false }, secrets: ["webhookSecret"] },
    },
  },
  builtin: true,
  disabled: false,
  enabled: true,
};
