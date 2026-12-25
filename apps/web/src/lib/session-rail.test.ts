import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  nextSessionRailPreference,
  parseSessionRailPreference,
  readSessionRailPreference,
  sessionRailFits,
  sessionRailStorageKey,
  sessionRailVisible,
  writeSessionRailPreference,
} from "./session-rail";

function stubStorage(initial: Record<string, string> = {}) {
  const store = new Map(Object.entries(initial));

  vi.stubGlobal("localStorage", {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
  });

  return store;
}

afterEach(() => vi.unstubAllGlobals());

test("session rail preference defaults open, toggles, and persists only explicit choices", () => {
  const store = stubStorage();

  expect(parseSessionRailPreference(null)).toBe("open");
  expect(parseSessionRailPreference("unexpected")).toBe("open");
  expect(readSessionRailPreference()).toBe("open");

  expect(nextSessionRailPreference("open")).toBe("collapsed");
  writeSessionRailPreference("collapsed");
  expect(store.get(sessionRailStorageKey)).toBe("collapsed");
  expect(readSessionRailPreference()).toBe("collapsed");
  expect(nextSessionRailPreference("collapsed")).toBe("open");
});

test("session rail visibility requires desktop pointer input, a 840px pane, and no other right panel", () => {
  expect(sessionRailFits(839)).toBe(false);
  expect(sessionRailFits(840)).toBe(true);
  expect(sessionRailVisible({ desktop: true, paneWidth: 840, preference: "open" })).toBe(true);
  expect(sessionRailVisible({ desktop: true, paneWidth: 840, preference: "collapsed" })).toBe(false);
  expect(sessionRailVisible({ desktop: false, paneWidth: 1440, preference: "open" })).toBe(false);
  expect(sessionRailVisible({ desktop: true, paneWidth: 839, preference: "open" })).toBe(false);
  expect(
    sessionRailVisible({ desktop: true, paneWidth: 1200, preference: "open", otherPanelOpen: true }),
  ).toBe(false);
});
