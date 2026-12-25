import { test, expect } from "bun:test";
import { createFakeDex, installFakeDex } from "./fake-dex.mjs";

const fake = installFakeDex(createFakeDex());
globalThis.definePlugin = (declaration) => declaration;
const { default: plugin } = await import("../mail/index.ts");

test("the installed declaration limits the event module to Gmail GET and keeps Tools without credentials or fetch", () => {
  expect(plugin.name).toBe("mail");
  expect(plugin.apiVersion).toBe(2);
  expect(plugin.events.config.secrets).toEqual(["gmailAccessToken"]);
  expect(plugin.events.fetch).toEqual({ origins: ["https://gmail.googleapis.com"] });
  expect(plugin.events.poll.intervalSeconds).toBe(60);
  expect(plugin.tools.config.secrets).toEqual([]);
  expect(plugin.tools.fetch).toBeUndefined();
  expect(plugin.tools.definitions.map((tool) => tool.name).sort()).toEqual(["read", "reply", "search", "send"]);
  for (const tool of plugin.tools.definitions) {
    expect(typeof plugin.handlers.tools[tool.name]).toBe("function");
  }
  const configSchema = plugin.events.config.schema;
  expect(configSchema.properties.notify.default).toBe(false);
});

test("installed Tools refuse before touching the cache or network, even with self-asserted identity arguments", async () => {
  const beforeFs = fake.calls.fs;
  const beforeFetch = fake.calls.fetch;
  const cases = [
    ["search", { query: "anything", botId: "spoofed", account: "alice@example.test", namespace: "33333333-3333-4333-8333-333333333333" }],
    ["read", { message: "m1", offset: 0 }],
    ["send", { to: ["bob@example.test"], subject: "Don't send", body: "No host confirmation" }],
    ["reply", { message: "m1", body: "No host confirmation" }],
  ];
  for (const [tool, args] of cases) {
    const result = await plugin.handlers.tools[tool]({
      args,
      config: {},
      credentials: {},
      operationKey: `call-${tool}`,
    });
    expect(result.isError).toBe(true);
    expect(result.content).toContain("unavailable in the installed package");
    if (tool === "search" || tool === "read") {
      expect(result.content).toContain("No cached mail was read");
    } else {
      expect(result.content).toContain("No message was sent");
    }
  }
  expect(fake.calls.fs).toBe(beforeFs);
  expect(fake.calls.fetch).toBe(beforeFetch);
});
