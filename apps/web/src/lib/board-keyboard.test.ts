import { describe, expect, it } from "vitest";
import { nextBoardFocusIndex } from "./board-keyboard";

describe("nextBoardFocusIndex", () => {
  it("returns -1 for empty lists", () => {
    expect(nextBoardFocusIndex(-1, 0, 1)).toBe(-1);
    expect(nextBoardFocusIndex(0, 0, -1)).toBe(-1);
  });

  it("starts at the first or last row when nothing is focused", () => {
    expect(nextBoardFocusIndex(-1, 4, 1)).toBe(0);
    expect(nextBoardFocusIndex(-1, 4, -1)).toBe(3);
  });

  it("wraps cleanly in both directions", () => {
    expect(nextBoardFocusIndex(0, 3, 1)).toBe(1);
    expect(nextBoardFocusIndex(2, 3, 1)).toBe(0);
    expect(nextBoardFocusIndex(0, 3, -1)).toBe(2);
  });
});
