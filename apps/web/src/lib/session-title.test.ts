import { expect, test } from "vite-plus/test";
import { readableSessionTitle, sessionDisplayTitle } from "./session-title";

test("readable titles pass through, machine payloads do not", () => {
  expect(readableSessionTitle("Fix the build please")).toBe("Fix the build please");
  expect(readableSessionTitle("  spaced   out\n message ")).toBe("spaced out message");
  expect(readableSessionTitle("Dex Task: build the sidebar")).toBe("Dex Task: build the sidebar");
  expect(readableSessionTitle("[iOS] 修复设置页")).toBe("[iOS] 修复设置页");
  expect(readableSessionTitle("[TODO] fix the build")).toBe("[TODO] fix the build");

  for (const payload of [
    '{"Title":"Ship it"}',
    '["run","bun","test"]',
    '{"Title":"Ship it"}',
    'Dex Task: {"Title":"Ship it"}',
    '```json {"a":1} ```',
    '<tool_call>{"name":"bash"}</tool_call>',
    '<invoke name="bash">ls</invoke>',
    'bash {"command":"echo hello"}',
    'session_report {"text":"done"}',
    "",
    "   ",
  ]) {
    expect(readableSessionTitle(payload), payload).toBe("");
  }
});

test("display title falls back to Main or the numbered session name", () => {
  expect(sessionDisplayTitle({ title: "anything", id: 3, main: true })).toBe("Main");
  expect(sessionDisplayTitle({ title: "Fix the build", id: 3 })).toBe("Fix the build");
  expect(sessionDisplayTitle({ title: '{"Title":"Ship it"}', id: 7 })).toBe("Session #7");
  expect(sessionDisplayTitle({ title: "", id: 7 })).toBe("Session #7");
  expect(sessionDisplayTitle({ title: 'bash {"command":"echo hello"}', id: 42 })).toBe("Session #42");
  expect(sessionDisplayTitle({ title: 'session_report {"text":"done"}', id: 42 })).toBe("Session #42");
  expect(sessionDisplayTitle({ title: "[iOS] 修复设置页", id: 42 })).toBe("[iOS] 修复设置页");
});
