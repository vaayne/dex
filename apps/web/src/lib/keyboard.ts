import type { NativeCommand } from "./native-host";
import { activeSurfaceRoots } from "./portal-container";

type Keys = Pick<
  KeyboardEvent,
  "key" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey" | "isComposing" | "keyCode" | "defaultPrevented"
> & { code?: string };

export function isComposing(event: Pick<Keys, "isComposing" | "keyCode">) {
  // WebKit can clear isComposing on the key that commits a candidate.
  return event.isComposing || event.keyCode === 229;
}

export function isPlainKey(event: Keys) {
  return (
    !event.defaultPrevented &&
    !isComposing(event) &&
    !event.altKey &&
    !event.shiftKey &&
    !event.ctrlKey &&
    !event.metaKey
  );
}

export function isCommandKey(event: Keys, shift = false, alt = false) {
  return (
    !event.defaultPrevented &&
    !isComposing(event) &&
    event.altKey === alt &&
    event.shiftKey === shift &&
    event.metaKey !== event.ctrlKey
  );
}

export function commandDigit(event: Keys, alt = false): number | undefined {
  if (!isCommandKey(event, false, alt)) return;

  // macOS Option+1..9 produces symbols ("¡", "™", etc.), so prefer event.code.
  const codeMatch = event.code ? /^Digit([1-9])$/.exec(event.code) : null;

  if (codeMatch) return Number(codeMatch[1]);

  if (/^[1-9]$/.test(event.key)) return Number(event.key);
}

export function workspaceCommand(event: Keys): NativeCommand | "help" | undefined {
  const key = event.key.toLowerCase();

  // macOS Option+B produces "∫", so match by physical key code as well.
  if (event.altKey && (key === "b" || event.code === "KeyB")) {
    return isCommandKey(event, false, true) ? "toggle-session-rail" : undefined;
  }

  if (!isCommandKey(event, key === "b" && event.shiftKey)) return;

  switch (key) {
    case "k":
      return "search";
    case "j":
      return "switcher";
    case "n":
      return "new-session";
    case "b":
      return event.shiftKey ? "board" : "toggle-sidebar";
    case ",":
      return "settings";
    case "/":
      return "help";
  }
}

const overlaySelector =
  '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [data-slot="popover-content"], [popover]:popover-open';

export function hasOpenOverlay(root?: ParentNode | null): boolean {
  if (root) return root.querySelector(overlaySelector) !== null;

  if (globalThis.document?.querySelector(overlaySelector) !== null) return true;

  for (const surfaceRoot of activeSurfaceRoots()) {
    if (surfaceRoot.querySelector(overlaySelector) !== null) return true;
  }

  const activeShadow = globalThis.document?.activeElement?.shadowRoot;

  return activeShadow ? activeShadow.querySelector(overlaySelector) !== null : false;
}

export function isEditable(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;

  const tag = target.tagName;

  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable;
}
