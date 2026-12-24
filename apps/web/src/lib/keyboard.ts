import type { NativeCommand } from "./native-host";

type Keys = Pick<
  KeyboardEvent,
  "key" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey" | "isComposing" | "keyCode" | "defaultPrevented"
>;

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

export function isCommandKey(event: Keys, shift = false) {
  return (
    !event.defaultPrevented &&
    !isComposing(event) &&
    !event.altKey &&
    event.shiftKey === shift &&
    event.metaKey !== event.ctrlKey
  );
}

export function workspaceCommand(event: Keys): NativeCommand | "help" | undefined {
  const key = event.key.toLowerCase();

  if (!isCommandKey(event, key === "b")) return;

  switch (key) {
    case "k":
      return "search";
    case "j":
      return "switcher";
    case "n":
      return "new-session";
    case "\\":
      return "toggle-sidebar";
    case "b":
      return "board";
    case ",":
      return "settings";
    case "/":
      return "help";
  }
}

export function hasOpenOverlay() {
  return (
    document.querySelector(
      '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [data-slot="popover-content"], [popover]:popover-open',
    ) !== null
  );
}

export function isEditable(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;

  const tag = target.tagName;

  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable;
}
