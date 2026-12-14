import { describe, expect, it } from "vitest";
import { briefPreview, isLongBrief, sortTimelineNewestFirst } from "./tasks";

describe("briefPreview", () => {
  it("returns empty string for empty or whitespace-only text", () => {
    expect(briefPreview(undefined)).toBe("");
    expect(briefPreview(null)).toBe("");
    expect(briefPreview("   \n\t  ")).toBe("");
  });

  it("extracts the first non-empty line and collapses whitespace", () => {
    expect(briefPreview("\n  First   line\twith   gaps \nSecond line")).toBe("First line with gaps");
  });
});

describe("isLongBrief", () => {
  it("returns false for empty or short briefs", () => {
    expect(isLongBrief([undefined, "", "   "])).toBe(false);
    expect(isLongBrief(["Short goal", "Two lines\nof criteria"])).toBe(false);
  });

  it("returns true when combined text exceeds 240 characters", () => {
    expect(isLongBrief(["a".repeat(240)])).toBe(false);
    expect(isLongBrief(["a".repeat(241)])).toBe(true);
    expect(isLongBrief(["a".repeat(130), "b".repeat(120)])).toBe(true);
  });

  it("returns true when total lines across brief parts exceed 4", () => {
    expect(isLongBrief(["1\n2\n3\n4"])).toBe(false);
    expect(isLongBrief(["1\n2\n3\n4\n5"])).toBe(true);
    expect(isLongBrief(["1\n2", "3\n4", "5"])).toBe(true);
  });
});

describe("sortTimelineNewestFirst", () => {
  it("sorts entries by seq descending without mutating the input", () => {
    const input = [
      { id: "a", seq: 1 },
      { id: "c", seq: 3 },
      { id: "b", seq: 2 },
    ];

    const sorted = sortTimelineNewestFirst(input);

    expect(sorted.map((item) => item.id)).toEqual(["c", "b", "a"]);
    expect(input.map((item) => item.id)).toEqual(["a", "c", "b"]);
  });
});
