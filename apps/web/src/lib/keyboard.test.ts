import { expect, test } from "vite-plus/test";
import { commandDigit, workspaceCommand } from "./keyboard";

test("Workspace commands require one command modifier and the exact shift state", () => {
  const keys = {
    key: "k",
    metaKey: true,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    keyCode: 0,
    defaultPrevented: false,
  };

  expect(workspaceCommand(keys)).toBe("search");
  expect(workspaceCommand({ ...keys, key: "j", metaKey: false, ctrlKey: true })).toBe("switcher");
  expect(workspaceCommand({ ...keys, key: "b" })).toBe("toggle-sidebar");
  expect(workspaceCommand({ ...keys, key: "b", altKey: true })).toBe("toggle-session-rail");
  expect(workspaceCommand({ ...keys, key: "∫", code: "KeyB", altKey: true })).toBe("toggle-session-rail");
  expect(workspaceCommand({ ...keys, key: "B", shiftKey: true })).toBe("board");
  expect(workspaceCommand({ ...keys, key: "b", altKey: true, shiftKey: true })).toBeUndefined();

  for (const extra of [
    { metaKey: false },
    { ctrlKey: true },
    { altKey: true },
    { shiftKey: true },
    { defaultPrevented: true },
    { isComposing: true },
    { keyCode: 229 },
  ]) {
    expect(workspaceCommand({ ...keys, ...extra })).toBeUndefined();
  }
});

test("commandDigit parses ⌘1–⌘9 and macOS ⌘⌥1–⌘⌥9 via event.code", () => {
  const base = {
    key: "1",
    code: "Digit1",
    metaKey: true,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    keyCode: 0,
    defaultPrevented: false,
  };

  expect(commandDigit(base)).toBe(1);
  expect(commandDigit({ ...base, key: "9", code: "Digit9" })).toBe(9);
  expect(commandDigit({ ...base, key: "0", code: "Digit0" })).toBeUndefined();
  expect(commandDigit({ ...base, shiftKey: true })).toBeUndefined();
  expect(commandDigit({ ...base, altKey: true })).toBeUndefined();
  expect(commandDigit({ ...base, key: "¡", code: "Digit1", altKey: true }, true)).toBe(1);
  expect(commandDigit({ ...base, key: "™", code: "Digit2", altKey: true }, true)).toBe(2);
  expect(commandDigit({ ...base, key: "3", code: undefined, altKey: true }, true)).toBe(3);
  expect(
    commandDigit({ ...base, key: "¡", code: "Digit1", altKey: true, shiftKey: true }, true),
  ).toBeUndefined();
});
