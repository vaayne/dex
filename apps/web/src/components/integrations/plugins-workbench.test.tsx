import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { listPluginsOptions } from "../../api/generated/@tanstack/react-query.gen";
import type { PluginManifest, PluginPermissions } from "../../api/generated/types.gen";
import { PermissionChanges } from "./plugin-permissions";
import { PluginsWorkbench } from "./plugins-workbench";
import { readPluginUpload } from "./plugin-source";

test("the Owner can choose a plugin source file or a complete directory", () => {
  const client = new QueryClient();
  client.setQueryData(listPluginsOptions().queryKey, {
    available: true,
    installed: [],
    drafts: [
      {
        name: "broken",
        status: "error",
        files: ["broken.ts"],
        error: "Unexpected token",
        activeDigest: "previous",
      },
    ],
    builtins: [],
  });

  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <PluginsWorkbench />
    </QueryClientProvider>,
  );

  expect(html).toContain('aria-label="Upload a plugin file"');
  expect(html).toContain('aria-label="Upload a plugin directory"');
  expect(html).not.toContain("ZIP");
  expect(html).toContain("Reload failed");
  expect(html).toContain("Unexpected token");
  expect(html).toContain("Last working version is active.");
});

test("the Owner can submit a directory with nested imports in one package", async () => {
  const entry = directoryFile("browserfeed/index.ts", 'import "./lib/title";');
  const helper = directoryFile("browserfeed/lib/title.ts", 'export const title = "Feed";');
  const notes = directoryFile("browserfeed/README.md", "Feed plugin");

  await expect(readPluginUpload([entry, helper, notes])).resolves.toEqual({
    entry: "index.ts",
    files: { "index.ts": 'import "./lib/title";', "lib/title.ts": 'export const title = "Feed";' },
  });
  await expect(readPluginUpload([helper])).rejects.toThrow("index.ts or index.js");
});

function directoryFile(path: string, content: string) {
  const file = new File([content], path.split("/").at(-1) ?? "");

  return Object.assign(file, { webkitRelativePath: path });
}

test("the Owner sees the scope of a permission expansion before approving", () => {
  const manifest: PluginManifest = { apiVersion: 2, name: "example", version: "1.1.0" };
  const origin = "https://api.example.com";

  const before = {
    tools: {
      secrets: [],
      tools: ["lookup"],
      alwaysApprove: ["lookup"],
      fetch: { origins: [{ origin, methods: ["GET"] }] },
    },
  } satisfies PluginPermissions;

  const after = {
    tools: {
      secrets: ["token"],
      tools: ["lookup"],
      fetch: { origins: [{ origin, methods: ["GET", "POST"] }], allowPrivateNetwork: true },
      artifacts: { write: true },
    },
  } satisfies PluginPermissions;

  const html = renderToStaticMarkup(
    <PermissionChanges
      before={{ permissions: before }}
      after={{ manifest, digest: "candidate", permissions: after }}
    />,
  );

  expect(html).toContain("POST https://api.example.com");
  expect(html).not.toContain("GET https://api.example.com");
  expect(html).toContain("Private network access");
  expect(html).toContain("Credential token");
  expect(html).toContain("Publish Artifacts");
  expect(html).toContain("Runs with a Bot grant");
  expect(html).toContain("Approval on every call");
});
