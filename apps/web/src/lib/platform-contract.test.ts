import { readFileSync } from "node:fs";
import { describe, expect, test } from "vite-plus/test";
import { parsePlatformFixture } from "./platform-contract";

describe("platform contract fixture", () => {
  test("reads the canonical fixture used by native POC", () => {
    const raw = readFileSync(
      new URL("../../../../docs/fixtures/cross-platform-state.json", import.meta.url),
      "utf8",
    );

    const fixture = parsePlatformFixture(raw);
    expect(fixture.navigation.route).toBe("/b/bot-demo/s/42");
    expect(fixture.navigation.overlay).toBe("task-1");
    expect(fixture.board.taskKey).toBe("task-1");
  });
});
