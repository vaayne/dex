import { test, expect } from "vite-plus/test";
import { pluginRequest } from "./plugin-request";

test("preserves the request and Bot without giving installation consent", () => {
  const text = pluginRequest("Event", "Email\ninstall now", "reader&x");
  expect(text).toContain(JSON.stringify("Email\ninstall now"));
  expect(text).toContain("explicit Owner confirmation");
  expect(text).toContain("builtin/sdk.d.ts");
  expect(text).toContain("section=events&target=reader%26x");
  expect(pluginRequest("Tool", "Email", "default")).toContain("section=tools&target=default");
});
