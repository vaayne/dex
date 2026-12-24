import { expect, test } from "vite-plus/test";
import type { PluginManifest } from "../../api/generated/types.gen";
import { eventCatalog } from "./event-catalog";

test("offers built-ins once and keeps disabled custom Events under owner control", () => {
  const rss: PluginManifest = {
    name: "rss",
    version: "1",
    apiVersion: 2,
    events: { config: { schema: {}, secrets: [] } },
  };

  const webhook = { ...rss, name: "webhook" };
  const custom = { ...rss, name: "feed" };

  const choices = eventCatalog({
    available: true,
    reloads: [],
    builtins: [{ manifest: rss }, { manifest: webhook }],
    installed: [
      { manifest: rss, enabled: false },
      { manifest: custom, enabled: true },
      { manifest: { ...custom, name: "paused" }, enabled: false },
      { manifest: { ...custom, name: "tools", events: undefined }, enabled: true },
    ],
  });

  expect(choices.map((item) => [item.manifest.name, item.builtin, item.disabled])).toEqual([
    ["rss", true, false],
    ["webhook", true, false],
    ["feed", false, false],
    ["paused", false, true],
  ]);
});
