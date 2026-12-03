import { describe, expect, it } from "vite-plus/test";
import { mcpServerName } from "./mcp-declaration";
import marketCatalog from "./mcp-market-catalog.json";
import { matchMcpPreset, mcpPresets, type McpPreset } from "./mcp-presets";

function allPresets(): McpPreset[] {
  return mcpPresets.flatMap(({ servers }) => servers);
}

function findPreset(name: string): McpPreset | undefined {
  return allPresets().find((preset) => preset.name === name);
}

describe("MCP presets", () => {
  it("includes every catalog entry alongside Google Workspace and Cloudflare Docs", () => {
    const presets = allPresets();
    const names = new Set(presets.map((preset) => preset.name));
    const urls = new Set(presets.map((preset) => preset.url));

    expect(presets.length).toBe(marketCatalog.length + 9);
    expect(names.size).toBe(presets.length);
    expect(urls.size).toBe(presets.length);

    for (const entry of marketCatalog) {
      expect(names.has(entry.id)).toBe(true);
    }

    expect(names.has("gmail")).toBe(true);
    expect(names.has("google-calendar")).toBe(true);
    expect(names.has("cloudflare-docs")).toBe(true);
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

  it("maps authentication modes from the catalog", () => {
    const github = findPreset("github");
    const tavily = findPreset("tavily");
    const exa = findPreset("exa");
    const neon = findPreset("neon");

    expect(github?.auth).toBe("header");
    expect(github?.headers?.[0]).toMatchObject({
      name: "Authorization",
      prefix: "Bearer ",
      secret: true,
      required: true,
    });

    expect(tavily?.auth).toBe("header");
    expect(tavily?.headers?.[0]).toMatchObject({
      name: "Authorization",
      prefix: "Bearer ",
      secret: true,
      required: true,
    });

    expect(exa?.auth).toBe("none");
    expect(neon?.auth).toBe("oauth");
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
