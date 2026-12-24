import { expect, test } from "vite-plus/test";
import { paletteKey, stepPaletteIndex } from "./session-switcher-keyboard";

const keys = {
  key: "",
  altKey: false,
  ctrlKey: false,
  metaKey: false,
  shiftKey: false,
  isComposing: false,
  keyCode: 0,
  defaultPrevented: false,
};

test("the palette accepts arrows, Control+N/P and plain Enter while ignoring IME and extra modifiers", () => {
  expect(paletteKey({ ...keys, key: "ArrowUp" })).toBe(-1);
  expect(paletteKey({ ...keys, key: "ArrowDown" })).toBe(1);
  expect(paletteKey({ ...keys, key: "n", ctrlKey: true })).toBe(1);
  expect(paletteKey({ ...keys, key: "p", ctrlKey: true })).toBe(-1);
  expect(paletteKey({ ...keys, key: "Enter" })).toBe("open");
  expect(paletteKey({ ...keys, key: "Enter", isComposing: true })).toBeUndefined();
  expect(paletteKey({ ...keys, key: "ArrowDown", keyCode: 229 })).toBeUndefined();
  expect(paletteKey({ ...keys, key: "n", ctrlKey: true, altKey: true })).toBeUndefined();
  expect(paletteKey({ ...keys, key: "n", ctrlKey: true, metaKey: true })).toBeUndefined();
  expect(paletteKey({ ...keys, key: "ArrowDown", defaultPrevented: true })).toBeUndefined();
});

test("stepping starts at the appropriate end and wraps in either direction", () => {
  expect(stepPaletteIndex(-1, 3, 1)).toBe(0);
  expect(stepPaletteIndex(-1, 3, -1)).toBe(2);
  expect(stepPaletteIndex(2, 3, 1)).toBe(0);
  expect(stepPaletteIndex(0, 3, -1)).toBe(2);
});
