import { expect, test } from "vite-plus/test";
import { parseAnsi } from "./ansi";

const esc = "\x1b";

test("terminal output keeps text and newlines without interpreting HTML", () => {
  expect(parseAnsi("<img src=x>\n  output\n")).toEqual([{ text: "<img src=x>\n  output\n", className: "" }]);
  expect(parseAnsi("")).toEqual([]);
});

test("SGR sets semantic colors and text styles until they are reset", () => {
  expect(
    parseAnsi(`${esc}[1;2;3;4;91merror${esc}[22;23;24m!${esc}[32m OK${esc}[39m.\n${esc}[93mwarn${esc}[m.`),
  ).toEqual([
    { text: "error", className: "text-red font-semibold opacity-70 italic underline" },
    { text: "!", className: "text-red" },
    { text: " OK", className: "text-green" },
    { text: ".\n", className: "" },
    { text: "warn", className: "text-orange" },
    { text: ".", className: "" },
  ]);
});

test("terminal strips cursor, mode, and OSC controls without adding links or changing styles", () => {
  const text = `${esc}[34mone${esc}[2J${esc}[?25ltwo${esc}]8;;https://example.test${esc}\\label${esc}]8;;\x07${esc}[0m.`;

  expect(parseAnsi(text)).toEqual([
    { text: "onetwolabel", className: "text-primary" },
    { text: ".", className: "" },
  ]);
  expect(parseAnsi(`start\x9b2J\x9d0;ignored\x9cend${esc}]unfinished`)).toEqual([
    { text: "startend", className: "" },
  ]);
});

test("extended color numbers do not turn on unrelated SGR styles", () => {
  expect(
    parseAnsi(
      `${esc}[38;5;31mindex${esc}[48;2;1;4;30mrgb${esc}[38:2::1:4:30mcolon${esc}[30mblack${esc}[97mwhite`,
    ),
  ).toEqual([
    { text: "indexrgbcolon", className: "" },
    { text: "black", className: "text-muted-foreground" },
    { text: "white", className: "text-foreground" },
  ]);
});
