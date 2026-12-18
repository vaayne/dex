import { describe, expect, it } from "vite-plus/test";
import { mcpServerName } from "./mcp-declaration";
import catalog from "./mcp-presets.json";
import { matchMcpPreset, mcpPresetIcon, mcpPresets, type McpPreset } from "./mcp-presets";

function allPresets(): McpPreset[] {
  return mcpPresets.flatMap(({ servers }) => servers);
}

function findPreset(name: string): McpPreset | undefined {
  return allPresets().find((preset) => preset.name === name);
}

function presetIcon(name: string): string | undefined {
  const preset = findPreset(name);

  return preset ? mcpPresetIcon(preset)?.path : undefined;
}

describe("MCP presets", () => {
  it("loads every group and entry from mcp-presets.json without duplicates", () => {
    const presets = allPresets();
    const expectedCount = catalog.groups.reduce((sum, group) => sum + group.servers.length, 0);
    const names = new Set(presets.map((preset) => preset.name));
    const urls = new Set(presets.map((preset) => preset.url));

    expect(mcpPresets.map(({ group }) => group)).toEqual(catalog.groups.map(({ group }) => group));
    expect(presets.length).toBe(expectedCount);
    expect(names.size).toBe(presets.length);
    expect(urls.size).toBe(presets.length);
    expect(names.has("gmail")).toBe(true);
    expect(names.has("google-calendar")).toBe(true);
    expect(names.has("cloudflare-docs")).toBe(true);
  });

  it("gives icons only to mapped presets and keeps them out of the preset draft", () => {
    const presets = allPresets();
    const withIcon = presets.filter((preset) => mcpPresetIcon(preset));
    const paths = new Set(withIcon.map((preset) => mcpPresetIcon(preset)?.path));

    expect(withIcon.length).toBe(24);
    expect(paths.size).toBe(Object.keys(catalog.icons).length);
    expect(paths.size).toBe(23);
    expect(presetIcon("cloudflare-docs")).toBe(presetIcon("cloudflare"));
    expect(presetIcon("gmail")).not.toBe(presetIcon("google-drive"));
    expect(presetIcon("context7")).toBeUndefined();
    expect(findPreset("gmail")).not.toHaveProperty("icon");
  });

  it("uses valid server names and HTTPS URLs without query or fragment", () => {
    for (const preset of allPresets()) {
      expect(mcpServerName.test(preset.name)).toBe(true);

      const parsed = new URL(preset.url);

      expect(parsed.protocol).toBe("https:");
      expect(parsed.username).toBe("");
      expect(parsed.password).toBe("");
      expect(parsed.search).toBe("");
      expect(parsed.hash).toBe("");
    }
  });

  it("loads header, none, oauth-client, and default oauth presets from JSON", () => {
    const github = findPreset("github");
    const tavily = findPreset("tavily");
    const exa = findPreset("exa");
    const neon = findPreset("neon");
    const gmail = findPreset("gmail");

    expect(github?.auth).toBe("header");
    expect(github?.headers?.[0]).toMatchObject({
      name: "Authorization",
      value: "",
      prefix: "Bearer ",
      secret: true,
      required: true,
      description: "Personal access token",
    });

    expect(tavily?.auth).toBe("header");
    expect(tavily?.headers?.[0]).toMatchObject({
      name: "Authorization",
      value: "",
      prefix: "Bearer ",
      secret: true,
      required: true,
      description: "Tavily API key",
    });

    expect(exa?.auth).toBe("none");
    expect(neon?.auth).toBe("oauth");
    expect(gmail?.auth).toBe("oauth-client");
  });

  it("matches English titles, Chinese aliases, tags, and multi-word queries", () => {
    const tencentDocs = findPreset("tdocs-app");
    const tianyancha = findPreset("tyc-mcp");
    const atlassian = findPreset("atlassian");
    const calendar = findPreset("google-calendar");

    expect(tencentDocs).toBeDefined();
    expect(tianyancha).toBeDefined();
    expect(atlassian).toBeDefined();
    expect(calendar).toBeDefined();

    if (!tencentDocs || !tianyancha || !atlassian || !calendar) return;

    expect(matchMcpPreset(tencentDocs, "腾讯文档")).toBe(true);
    expect(matchMcpPreset(tencentDocs, "Tencent Docs")).toBe(true);
    expect(matchMcpPreset(tianyancha, "天眼查")).toBe(true);
    expect(matchMcpPreset(atlassian, "jira")).toBe(true);
    expect(matchMcpPreset(calendar, "google calendar")).toBe(true);
    expect(matchMcpPreset(tencentDocs, "jira")).toBe(false);
  });
});
