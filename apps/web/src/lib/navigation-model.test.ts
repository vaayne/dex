import { expect, test } from "vite-plus/test";
import { buildNavigationModel } from "./navigation-model";
import fixture from "../../../../docs/fixtures/host-bridge.json";

test("navigation preserves artifact order and source, then clears on a route change", () => {
  const sample = fixture.webToHost.find((row) => row.op === "navigationModel")!.model!;

  const input = {
    bots: [],
    visits: [{ botId: "default", id: 2, title: "Review", at: 1 }],
    now: 10,
    attention: 2,
    errors: 0,
    currentBotId: "default",
    artifacts: sample.artifacts,
  };

  const { model } = buildNavigationModel({ ...input, sessionId: 1 });
  expect(model.items.map((item) => item.id)).toEqual(fixture.enums.navigationItem);
  expect(model.items.find((item) => item.id === "board")?.badge).toBe(2);
  expect(model.sessionGroups[0].sessions[0]).toEqual({
    id: 2,
    title: "Review",
    botId: "default",
    state: "idle",
    unread: false,
  });
  expect(model.artifacts).toEqual([
    { id: "doc", name: "Notes", version: 2, botId: "default", sessionId: 1 },
    { id: "html", name: "Report", version: 3, botId: "default", sessionId: 2 },
  ]);
  expect(buildNavigationModel(input).model.artifacts).toEqual([]);
});
