import { expect, test } from "vite-plus/test";
import { backLabel, formatTabBadge, parentRoute } from "./route-parent";

test("root workspace destinations and settings siblings have no structural parent", () => {
  for (const path of [
    "/",
    "/b/default",
    "/b/default/",
    "/b/coordinator/s/42",
    "/board",
    "/artifacts",
    "/automations",
    "/integrations",
    "/bots",
    "/projects",
    "/settings",
    "/settings/general",
    "/settings/providers",
    "/settings/runners",
    "/settings/prompts",
    "/settings/about",
  ]) {
    expect(parentRoute(path), path).toBeUndefined();
  }
});

test("subpages resolve deterministic structural parent routes", () => {
  const cases: readonly [string, string | undefined, string][] = [
    ["/board/T-42", undefined, "/board"],
    ["/projects/proj-1/settings", undefined, "/projects"],
    ["/b/coder/bot", undefined, "/b/coder"],
    ["/b/coder/integrations", undefined, "/b/coder/bot"],
    ["/b/coder/skills", undefined, "/b/coder/bot"],
    ["/b/coder/automations/a1", undefined, "/automations?bot=coder"],
    ["/b/coder/s/99", undefined, "/b/coder"],
    ["/b/coder/event/12", "?subscriptionId=sub%201", "/integrations/events/sub%201"],
    ["/b/coder/event/12", undefined, "/integrations?section=plugins"],
    ["/integrations/events/sub-1", undefined, "/integrations?section=plugins"],
    ["/channels/ch-1", undefined, "/integrations"],
    ["/artifacts", "?bot=work", "/b/work"],
    ["/artifacts", "?artifact=a1", "/artifacts"],
    ["/artifacts", "?artifact=a1&project=p1&bot=work&version=2", "/artifacts?project=p1&bot=work"],
    ["/automations", "?bot=work", "/b/work"],
  ];

  for (const [path, search, expected] of cases) {
    expect(parentRoute(path, search), `${path}${search ?? ""}`).toBe(expected);
  }
});

test("backLabel describes the resolved return target clearly", () => {
  expect(backLabel("/projects")).toBe("Back to Projects");
  expect(backLabel("/projects/a/settings")).toBe("Back to project settings");
  expect(backLabel("/board?project=p1&q=311")).toBe("Back to Board");
  expect(backLabel("/bots")).toBe("Back to Bots");
  expect(backLabel("/integrations?section=plugins")).toBe("Back to Plugins");
  expect(backLabel("/integrations/events/e1")).toBe("Back to Event");
  expect(backLabel("/automations?bot=dex")).toBe("Back to Automations");
  expect(backLabel("/b/coordinator/s/42")).toBe("Back to project chat");
  expect(backLabel("/b/dex")).toBe("Back to chat");
  expect(backLabel("/b/dex/s/9")).toBe("Back");
});

test("formatTabBadge caps counts at 99+", () => {
  expect(formatTabBadge(0)).toBe("");
  expect(formatTabBadge(-1)).toBe("");
  expect(formatTabBadge(7)).toBe("7");
  expect(formatTabBadge(99)).toBe("99");
  expect(formatTabBadge(100)).toBe("99+");
});
