import { switcherGroups, switcherKey, type SwitcherSession } from "./session-switcher";

// Persisted preferences and layout thresholds for the desktop Chat session rail.
// The rail lives only in the Web Chat layout. Keep these pure helpers separate so
// the layout component and unit tests share one source of truth.

export const sessionRailStorageKey = "dex-chat-session-rail";

/** The rail width in CSS pixels. The Chat column keeps at least 512px at the fit threshold. */
export const sessionRailWidth = 272;

/** The minimum stage width beside the left sidebar that fits the Chat column and the rail together. */
export const sessionRailMinPaneWidth = 840;

/** Desktop pointer windows may show the rail, independent of the left sidebar. */
export const sessionRailMediaQuery = "(min-width: 1024px) and (pointer: fine)";

export type SessionRailPreference = "open" | "collapsed";

export function parseSessionRailPreference(value: string | null | undefined): SessionRailPreference {
  return value === "collapsed" ? "collapsed" : "open";
}

export function readSessionRailPreference(): SessionRailPreference {
  try {
    return parseSessionRailPreference(globalThis.localStorage?.getItem(sessionRailStorageKey));
  } catch {
    return "open";
  }
}

export function writeSessionRailPreference(preference: SessionRailPreference) {
  try {
    globalThis.localStorage?.setItem(sessionRailStorageKey, preference);
  } catch {
    // Storage can be blocked in restricted contexts. Keep the in-memory choice.
  }
}

export function nextSessionRailPreference(preference: SessionRailPreference): SessionRailPreference {
  return preference === "open" ? "collapsed" : "open";
}

export function sessionRailFits(paneWidth: number) {
  return paneWidth >= sessionRailMinPaneWidth;
}

export function sessionRailMode(desktop: boolean, paneWidth: number) {
  return desktop && sessionRailFits(paneWidth);
}

export function sessionRailVisible({
  desktop,
  paneWidth,
  preference,
  otherPanelOpen = false,
}: {
  desktop: boolean;
  paneWidth: number;
  preference: SessionRailPreference;
  otherPanelOpen?: boolean;
}) {
  return sessionRailMode(desktop, paneWidth) && !otherPanelOpen && preference === "open";
}

export type SessionRailShortcut =
  | { slot: number; target: "main" }
  | { slot: number; target: "session"; key: string; botId: string; sessionId: number };

export function sessionRailShortcutTargets(
  groups: Record<
    (typeof switcherGroups)[number],
    readonly { root: { session: Pick<SwitcherSession, "id" | "botId"> } }[]
  >,
): SessionRailShortcut[] {
  const shortcuts: SessionRailShortcut[] = [{ slot: 1, target: "main" }];

  for (const id of switcherGroups) {
    for (const entry of groups[id]) {
      if (shortcuts.length >= 9) return shortcuts;

      const { session } = entry.root;

      shortcuts.push({
        slot: shortcuts.length + 1,
        target: "session",
        key: switcherKey(session),
        botId: session.botId,
        sessionId: session.id,
      });
    }
  }

  return shortcuts;
}
