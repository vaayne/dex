import { afterEach, expect, test, vi } from "vite-plus/test";
import { hasOpenOverlay } from "./keyboard";
import { deepActiveElement, registerSurfaceRoot } from "./portal-container";
import { isNativeHostPath, isSurfacePath, resolveRoute } from "./routes-manifest";
import { createShadowSurfaceBridge, parseSurfaceInboundEvent } from "./surface-bridge";

afterEach(() => {
  vi.unstubAllGlobals();
});

test("shared routes.json resolves canonical routes, ownership, and legacy redirects", () => {
  expect(resolveRoute("/")).toEqual({
    path: "/b/default",
    spec: expect.objectContaining({ id: "bot-main", owner: "surface" }),
    params: { botId: "default" },
  });

  expect(isNativeHostPath("/board")).toBe(true);
  expect(isNativeHostPath("/board?bot=alpha")).toBe(true);
  expect(isNativeHostPath("/settings")).toBe(true);
  expect(isNativeHostPath("/settings/general")).toBe(true);
  expect(isNativeHostPath("/bots")).toBe(true);

  expect(isSurfacePath("/b/default")).toBe(true);
  expect(isSurfacePath("/b/default/s/42")).toBe(true);
  expect(isSurfacePath("/board/T-12")).toBe(true);
  expect(isSurfacePath("/tasks/T-12")).toBe(true);
  expect(resolveRoute("/tasks/T-12")?.path).toBe("/board/T-12");
  expect(resolveRoute("/b/alpha/skills")?.path).toBe("/b/alpha/integrations?section=skills");
  expect(resolveRoute("/b/alpha/channels")?.path).toBe("/b/alpha/bot#channels");
  expect(resolveRoute("/b/alpha/artifacts?artifact=abc&version=2")?.path).toBe(
    "/artifacts?artifact=abc&version=2",
  );
  expect(resolveRoute("/settings/prompts")?.spec.owner).toBe("surface");

  expect(resolveRoute("//evil.example/board")).toBeNull();
  expect(resolveRoute("/b/default/s/0")).toBeNull();
  expect(resolveRoute("/b/default/s/not-a-number")).toBeNull();
});

test("DexShell/2 surface bridge parses and dispatches inbound events and rejects invalid paths", () => {
  const outbound: string[] = [];
  const seen: string[] = [];

  const bridge = createShadowSurfaceBridge((raw) => outbound.push(raw), {
    onNavigate: (path) => seen.push(`nav:${path}`),
    onAppearance: (value) => seen.push(`theme:${value}`),
    onChatWidth: (value) => seen.push(`width:${value}`),
    onCommand: (cmd) => seen.push(`cmd:${cmd}`),
    onBack: () => seen.push("back"),
  });

  expect(
    bridge.receiveRaw(JSON.stringify({ name: "dex-native-navigate", detail: "/b/alpha/bot#channels" })),
  ).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-appearance", detail: "dark" }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-chat-width", detail: "wide" }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-command", detail: "search" }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-back", detail: true }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-navigate", detail: "//evil.com" }))).toBe(
    false,
  );
  expect(parseSurfaceInboundEvent("not-json")).toBeNull();

  expect(seen).toEqual(["nav:/b/alpha/bot#channels", "theme:dark", "width:wide", "cmd:search", "back"]);

  bridge.emit({ op: "ready", embedded: true });
  bridge.emit({ op: "navigate", path: "/board" });
  bridge.emit({ op: "shortcut", action: "escape" });
  expect(outbound.map((raw) => JSON.parse(raw))).toEqual([
    { op: "ready", embedded: true },
    { op: "navigate", path: "/board" },
    { op: "shortcut", action: "escape" },
  ]);
});

test("hasOpenOverlay and deepActiveElement inspect registered Shadow DOM surface roots", () => {
  let menuMounted = false;

  const fakeSurfaceRoot = {
    querySelector: (selector: string): Element | null =>
      // SAFETY: querySelector return value is only checked for non-null in hasOpenOverlay.
      menuMounted && selector.includes('[role="menu"]') ? ({} as Element) : null,
  };

  vi.stubGlobal("document", {
    querySelector: () => null,
    activeElement: null,
  });

  const unregister = registerSurfaceRoot(fakeSurfaceRoot);

  try {
    expect(hasOpenOverlay()).toBe(false);
    menuMounted = true;
    expect(hasOpenOverlay()).toBe(true);
  } finally {
    unregister();
  }

  expect(hasOpenOverlay()).toBe(false);

  const leafButton = { tagName: "BUTTON" };
  const shadowHost = { shadowRoot: { activeElement: leafButton } };

  vi.stubGlobal("document", {
    querySelector: () => null,
    activeElement: shadowHost,
  });

  expect(deepActiveElement()).toBe(leafButton);
});
