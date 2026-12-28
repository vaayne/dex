import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, expect, test, vi } from "vite-plus/test";
import { NavigationContext, useNavigationModel } from "../lib/navigation-model";
import { getHealthQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { Sidebar } from "./sidebar";
import { applyNativeShellClass, isNativeMac, isNativeMobile, isNativeWorkspace } from "../lib/native-host";
import { getWorkspaceInfo, WorkspaceSettings } from "./workspace-settings";

const nativeUA = "Mozilla/5.0 DexWorkspace/1";
const settingsHref = 'href="dex-workspace://settings"';

afterEach(() => vi.unstubAllGlobals());

test.each([
  [nativeUA, true],
  ["DexWorkspace/1 Mozilla/5.0", true],
  ["Mozilla/5.0", false],
  ["Mozilla/5.0 DexWorkspace/10", false],
  ["Mozilla/5.0 NotDexWorkspace/1", false],
])("detects the exact native token in %s", (userAgent, expected) => {
  expect(isNativeWorkspace(userAgent)).toBe(expected);
});

test.each([
  ["DexWorkspace/1 DexPlatform/macOS", true, false],
  ["DexWorkspace/1 DexPlatform/iOS", false, true],
  ["DexWorkspace/1 DexPlatform/Android", false, true],
  ["DexWorkspace/1 DexPlatform/macOS-extra", false, false],
  ["DexPlatform/macOS", false, false],
  ["DexPlatform/Android", false, false],
])("recognizes exact native platform tokens in %s", (userAgent, mac, mobile) => {
  expect(isNativeMac(userAgent)).toBe(mac);
  expect(isNativeMobile(userAgent)).toBe(mobile);
});

test("recognizes a local Apple workspace even when the custom scheme has an opaque origin", () => {
  vi.stubGlobal("navigator", { userAgent: `${nativeUA} DexPlatform/macOS` });
  vi.stubGlobal("window", { location: new URL("dex-local://workspace/") });
  expect(getWorkspaceInfo()?.isLocal).toBe(true);
});

test("applies native shell styles only when the user agent has the native token", () => {
  const classes = new Set(["dark"]);

  vi.stubGlobal("document", {
    documentElement: {
      dataset: {},
      classList: {
        toggle: (token: string, enabled: boolean) => {
          if (enabled) classes.add(token);
          else classes.delete(token);

          return enabled;
        },
      },
    },
  });
  vi.stubGlobal("navigator", { userAgent: nativeUA });

  expect(applyNativeShellClass()).toBe(true);
  expect(classes).toEqual(new Set(["dark", "dex-native"]));

  for (const platform of ["iOS", "Android"]) {
    expect(applyNativeShellClass(document.documentElement, `${nativeUA} DexPlatform/${platform}`)).toBe(true);
    expect(classes).toEqual(new Set(["dark", "dex-native", "dex-mobile"]));
  }

  expect(applyNativeShellClass(document.documentElement, "Mozilla/5.0")).toBe(false);
  expect(classes).toEqual(new Set(["dark"]));
});

test.each([
  ["dex-local://workspace/", true],
  ["https://dex.example/", false],
])("prepares macOS vibrancy before paint at %s only for the native workspace", (url, merged) => {
  const classes = new Map<string, boolean>();

  vi.stubGlobal("window", { location: new URL(url) });
  vi.stubGlobal("document", {
    documentElement: {
      dataset: {},
      classList: { toggle: classes.set.bind(classes) },
    },
  });

  expect(applyNativeShellClass(document.documentElement, `${nativeUA} DexPlatform/macOS DexShell/2`)).toBe(
    true,
  );
  expect(classes.get("dex-macos-vibrancy")).toBe(merged);
});

test("handles startup without browser globals", () => {
  vi.stubGlobal("document", undefined);
  vi.stubGlobal("navigator", undefined);
  expect(isNativeWorkspace()).toBe(false);
  expect(applyNativeShellClass()).toBe(false);
});

async function renderSidebar(manageUsers?: boolean) {
  const client = new QueryClient({ defaultOptions: { queries: { enabled: false } } });

  client.setQueryData(getHealthQueryKey(), { status: "ok", manageUsers });

  const router = createRouter({
    routeTree: createRootRoute({
      component: function TestSidebar() {
        return createElement(
          NavigationContext.Provider,
          { value: useNavigationModel() },
          createElement(Sidebar, {
            path: "/",
            statuses: new Map(),
            attentionCount: 0,
            lead: null,
            onSearch: () => {},
          }),
        );
      },
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();

  return renderToStaticMarkup(
    createElement(QueryClientProvider, { client }, createElement(RouterProvider, { router })),
  );
}

test.each([
  ["dex-local://workspace", "workspace"],
  ["https://local.dex.internal", "local.dex.internal"],
])("user sees a friendly name for the native local workspace at %s", async (origin, host) => {
  vi.stubGlobal("navigator", { userAgent: nativeUA });
  vi.stubGlobal("window", { location: { origin, host } });

  const settings = renderToStaticMarkup(createElement(WorkspaceSettings));
  const sidebar = await renderSidebar();

  expect(settings).toContain("Local Workspace · On this device");
  expect(settings).not.toContain(origin);
  expect(settings).toContain(settingsHref);
  expect(sidebar).toContain('aria-label="Switch workspace, Local Workspace"');
  expect(sidebar).toContain(">On this device<");
  expect(sidebar).toContain(settingsHref);
  const workspaceNavigation = sidebar.indexOf('<nav aria-label="Workspace"');
  expect(workspaceNavigation).toBeGreaterThan(-1);
  const endOfNavigation = sidebar.indexOf("</nav>", workspaceNavigation);
  expect(endOfNavigation).toBeGreaterThan(workspaceNavigation);
  expect(sidebar.indexOf(settingsHref)).toBeGreaterThan(endOfNavigation);
});

test.each([
  ["https://dex.example.com:8443", "dex.example.com:8443", "dex.example.com:8443"],
  ["null", "", "null"],
])("user sees the remote workspace label for origin %s", async (origin, host, label) => {
  vi.stubGlobal("navigator", { userAgent: nativeUA });
  vi.stubGlobal("window", { location: { origin, host } });

  const sidebar = await renderSidebar();
  const settings = renderToStaticMarkup(createElement(WorkspaceSettings));

  expect(sidebar).toContain(`aria-label="Switch workspace, ${label}"`);
  expect(sidebar).toContain(">Remote server<");
  expect(sidebar).toContain(settingsHref);
  expect(settings).toContain(`${origin} · Remote server`);
});

test.each(["Mozilla/5.0", "Mozilla/5.0 DexWorkspace/10"])(
  "user has no switcher without the exact native user agent token: %s",
  async (userAgent) => {
    vi.stubGlobal("navigator", { userAgent });
    vi.stubGlobal("window", { location: new URL("https://dex.example.com") });

    const sidebar = await renderSidebar();

    expect(sidebar).toContain(">Settings");
    expect(sidebar).not.toContain(settingsHref);
    expect(renderToStaticMarkup(createElement(WorkspaceSettings))).toBe("");
  },
);

test.each([true, false])(
  "account sidebar presents workspace routes for manageUsers=%s",
  async (manageUsers) => {
    const sidebar = await renderSidebar(manageUsers);

    expect(sidebar).toContain('aria-label="Bots"');
    expect(sidebar).toContain('aria-label="Settings"');
    expect(sidebar).toContain('aria-label="Workspace"');
    expect(sidebar).toContain('href="/board"');
    expect(sidebar).toContain('aria-label="Search bots and sessions"');
  },
);
