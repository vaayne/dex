import { expect, test } from "vite-plus/test";
import { paletteAction } from "./palette-keyboard";

const key = {
  key: "Enter",
  metaKey: false,
  ctrlKey: false,
  altKey: false,
  shiftKey: false,
  isComposing: false,
  keyCode: 13,
};

test("session search leaves composition and text selection to the input", () => {
  expect(paletteAction({ ...key, isComposing: true })).toBeUndefined();
  expect(paletteAction({ ...key, keyCode: 229 })).toBeUndefined();
  expect(paletteAction({ ...key, key: "ArrowUp", shiftKey: true })).toBeUndefined();
  expect(paletteAction({ ...key, key: "n" })).toBeUndefined();
  expect(paletteAction({ ...key, key: "n", ctrlKey: true })).toBe("next");
  expect(paletteAction({ ...key, key: "p", ctrlKey: true })).toBe("previous");
});
