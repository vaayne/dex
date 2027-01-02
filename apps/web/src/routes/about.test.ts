import type { Health, SystemStatus } from "../api/generated/types.gen";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, expect, test, vi } from "vite-plus/test";
import { getHealthOptions, getSystemStatusOptions } from "../api/generated/@tanstack/react-query.gen";
import { AppProvider } from "../lib/app-state";
import { listenToThinShell, type NativeAppInfo } from "../lib/native-host";
import { AboutPage } from "./about";

const baseHealth: Health = {
  status: "ok",
  version: "0.22.0",
  startedAt: 1_700_000_000_000,
  dataDir: "/tmp/dex",
  runtimeReady: true,
};

const baseStatus: SystemStatus = {
  version: "0.22.0",
  startedAt: 1_700_000_000_000,
  state: "idle",
  updateChannel: "stable",
  updateAvailable: false,
  capability: { supported: false, canRestart: false, reason: "not-writable" },
  backups: [],
};

afterEach(() => vi.unstubAllGlobals());

async function renderAbout(
  options: {
    userAgent?: string;
    origin?: string;
    appInfo?: NativeAppInfo;
    status?: SystemStatus;
  } = {},
) {
  const page = Object.assign(new EventTarget(), {
    location: new URL(options.origin ?? "https://dex.example/settings/about"),
    webkit: { messageHandlers: { dexHost: { postMessage: () => {} } } },
  });

  vi.stubGlobal("window", page);
  vi.stubGlobal("navigator", { userAgent: options.userAgent ?? "Mozilla/5.0" });
  vi.stubGlobal("location", page.location);

  const stop = options.appInfo ? listenToThinShell(() => {}) : undefined;

  if (options.appInfo) {
    page.dispatchEvent(new CustomEvent("dex-native-app-info", { detail: options.appInfo }));
  }

  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  client.setQueryData(getHealthOptions().queryKey, baseHealth);
  client.setQueryData(getSystemStatusOptions().queryKey, options.status ?? baseStatus);

  const router = createRouter({
    routeTree: createRootRoute({ component: () => createElement(AboutPage) }),
    history: createMemoryHistory({ initialEntries: ["/settings/about"] }),
  });

  await router.load();

  try {
    return renderToStaticMarkup(
      createElement(
        QueryClientProvider,
        { client },
        createElement(AppProvider, null, createElement(RouterProvider, { router })),
      ),
    );
  } finally {
    stop?.();
    client.clear();
  }
}

test("local workspace hides server update controls and shows app update section", async () => {
  const html = await renderAbout({
    userAgent: "DexWorkspace/1 DexPlatform/macOS DexShell/2",
    origin: "dex-local://workspace/settings/about",
    appInfo: {
      version: "0.22.0",
      build: "105",
      platform: "macos",
      managed: "self",
      available: "0.23.0",
      lastCheck: 1_700_000_000_000,
      phase: "idle",
    },
  });

  expect(html.indexOf(">This app<")).toBeGreaterThan(0);
  expect(html.indexOf(">This app<")).toBeLessThan(html.indexOf(">This server<"));
  expect(html).toContain("0.22.0 (105)");
  expect(html).toContain("macOS");
  expect(html).toContain("Direct release");
  expect(html).toContain("Update available: 0.23.0");
  expect(html).toContain("Check for app updates");
  expect(html).toContain("This workspace runs inside the app and updates with it.");
  expect(html).not.toContain("Update channel");
  expect(html).not.toContain("Check for server updates");
  expect(html).not.toContain("executable directory is not writable");
});

test("This app section adapts to page, downloading, installing, development, and store builds", async () => {
  const iosPage = await renderAbout({
    userAgent: "DexWorkspace/1 DexPlatform/iOS DexShell/2",
    origin: "https://dex.example/settings/about",
    appInfo: { version: "0.22.0", platform: "ios", managed: "page", phase: "idle" },
  });

  expect(iosPage).toContain("iOS");
  expect(iosPage).toContain("App Store");
  expect(iosPage).toContain("Check for app updates");
  expect(iosPage).toContain("Check for server updates");

  const downloading = await renderAbout({
    userAgent: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    origin: "https://dex.example/settings/about",
    appInfo: { version: "0.22.0", managed: "self", phase: "downloading", progress: 42 },
  });

  expect(downloading).toContain("Downloading update (42%)…");
  expect(downloading).toContain("disabled");

  const installing = await renderAbout({
    userAgent: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    origin: "https://dex.example/settings/about",
    appInfo: { version: "0.22.0", managed: "self", phase: "installing" },
  });

  expect(installing).toContain("Installing…");

  const dev = await renderAbout({
    userAgent: "DexWorkspace/1 DexPlatform/macOS DexShell/2",
    origin: "https://dex.example/settings/about",
    appInfo: { version: "", managed: "development", phase: "idle" },
  });

  expect(dev).toContain("Development");
  expect(dev).toContain("Development build");
  expect(dev).toContain("This is a development build. Self-update is available only on release builds.");
  expect(dev).not.toContain("Check for app updates");

  const store = await renderAbout({
    userAgent: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    origin: "https://dex.example/settings/about",
    appInfo: { version: "0.22.0", managed: "store", store: "Google Play", phase: "idle" },
  });

  expect(store).toContain("Google Play");
  expect(store).toContain("Google Play manages updates for this app.");
  expect(store).not.toContain("Check for app updates");
});
