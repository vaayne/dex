import { expect, test } from "vite-plus/test";
import { formatTabBadge, isMobileTabRoot, mobileBackLabel, mobileParentRoute } from "./mobile-nav";

test.each(["/bots"])("keeps %s and its trailing slash as the phone home root", (path) => {
  expect(isMobileTabRoot(path)).toBe(true);
  expect(isMobileTabRoot(path + "/")).toBe(true);
  expect(isMobileTabRoot(path + "/other")).toBe(false);
});

test.each([
  ["/b/default", "", "/bots", "Back to Bots"],
  ["/b/default/s/42", "", "/bots", "Back to Bots"],
  ["/b/default/event/42", "?subscriptionId=feed", "/integrations/events/feed", "Back to Event"],
  ["/integrations/events/feed", "", "/integrations?section=plugins", "Back to Plugins"],
  ["/board", "", "/bots", "Back to Bots"],
  ["/board/T-143", "", "/board", "Back to Board"],
  ["/settings", "", "/bots", "Back to Bots"],
  ["/settings/general", "", "/settings", "Back to Settings"],
  ["/integrations", "", "/bots", "Back to Bots"],
  ["/b/default/bot", "", "/b/default", "Back"],
  ["/b/default/integrations", "", "/b/default/bot", "Back"],
  ["/b/default/skills", "", "/b/default/bot", "Back"],
  ["/b/default/channels", "", "/b/default/bot", "Back"],
  ["/b/default/channels/telegram", "", "/b/default/bot", "Back"],
  ["/b/default/automations/daily", "", "/automations?bot=default", "Back to Automations"],
  ["/artifacts", "?bot=work", "/b/work", "Back"],
  ["/automations", "?bot=work", "/b/work", "Back"],
  ["/sessions", "?bot=work", "/b/work", "Back"],
  ["/artifacts", "", "/bots", "Back to Bots"],
  ["/automations", "", "/bots", "Back to Bots"],
  ["/sessions", "", "/bots", "Back to Bots"],
  ["/unknown", "", "/bots", "Back to Bots"],
])("returns from %s with query %s", (path, query, parent, label) => {
  expect(isMobileTabRoot(path)).toBe(false);
  expect(mobileParentRoute(path, query)).toBe(parent);
  expect(mobileBackLabel(path, query)).toBe(label);
});

test.each([
  [-1, ""],
  [0, ""],
  [1, "1"],
  [99, "99"],
  [100, "99+"],
] as const)("displays a badge for %i items", (count, label) => expect(formatTabBadge(count)).toBe(label));

test("only negotiated phone hosts have three roots", () => {
  for (const path of ["/board", "/projects"]) {
    expect(isMobileTabRoot(path, true)).toBe(true);
    expect(isMobileTabRoot(path)).toBe(false);
  }

  for (const path of [
    "/settings",
    "/artifacts",
    "/integrations",
    "/b/default",
    "/b/default/s/42",
    "/settings/general",
  ])
    expect(isMobileTabRoot(path, true)).toBe(false);
});

test("phone Back uses the originating tab and the Coordinator session route", () => {
  expect(mobileParentRoute("/b/coordinator/s/42", "", "/projects")).toBe("/projects");
  expect(mobileParentRoute("/b/coordinator/s/42", "", "/bots")).toBe("/bots");
  expect(mobileParentRoute("/b/dex", "", "/projects")).toBe("/bots");
  expect(mobileParentRoute("/artifacts", "?bot=work", "/board")).toBe("/b/work");
  expect(mobileParentRoute("/settings", "", "/board")).toBe("/board");
  expect(mobileParentRoute("/integrations", "", "/projects")).toBe("/settings");
});

test("phone Back keeps Board filters and uses the Artifacts source before the bot filter", () => {
  expect(mobileParentRoute("/settings", "", "/board?project=dex")).toBe("/board?project=dex");
  expect(mobileBackLabel("/settings", "", "/board?project=dex")).toBe("Back to Board");
  expect(mobileParentRoute("/artifacts", "?bot=dex", "/board", "/settings")).toBe("/settings");
  expect(mobileParentRoute("/artifacts", "", "/bots", "/b/dex/s/9")).toBe("/b/dex/s/9");
});
