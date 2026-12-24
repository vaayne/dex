import { expect, test } from "vite-plus/test";
import { workspaceCommand } from "./keyboard";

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
  expect(workspaceCommand({ ...keys, key: "B", shiftKey: true })).toBe("board");
  expect(workspaceCommand({ ...keys, key: "b" })).toBeUndefined();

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
