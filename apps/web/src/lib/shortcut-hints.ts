import { useSyncExternalStore } from "react";
import { hasOpenOverlay } from "./keyboard";
import { isApplePlatform } from "./native-host";

const hintDelayMs = 180;

let visible = false;
let timer: ReturnType<typeof setTimeout> | null = null;
let subscribers = 0;
let listening = false;
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

function clearTimer() {
  if (timer !== null) {
    clearTimeout(timer);
    timer = null;
  }
}

function hide() {
  clearTimer();

  if (!visible) return;
  visible = false;
  emit();
}

function isPrimaryMod(event: KeyboardEvent) {
  return isApplePlatform() ? event.key === "Meta" : event.key === "Control";
}

function primaryModHeld(event: KeyboardEvent) {
  return isApplePlatform() ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
}

function onKeyDown(event: KeyboardEvent) {
  if (hasOpenOverlay()) {
    hide();

    return;
  }

  if (isPrimaryMod(event)) {
    if (event.repeat || event.shiftKey) return;

    if (!visible && timer === null) {
      timer = setTimeout(() => {
        timer = null;

        if (!hasOpenOverlay()) {
          visible = true;
          emit();
        }
      }, hintDelayMs);
    }

    return;
  }

  // Allow adding Alt while holding Command/Control so users can preview ⌘⌥ shortcuts too.
  if (event.key === "Alt" && primaryModHeld(event) && !event.shiftKey) return;

  hide();
}

function onKeyUp(event: KeyboardEvent) {
  if (isPrimaryMod(event) || !primaryModHeld(event)) hide();
}

function onVisibilityChange() {
  if (document.hidden) hide();
}

function attach() {
  if (listening || typeof window === "undefined") return;
  listening = true;
  window.addEventListener("keydown", onKeyDown, true);
  window.addEventListener("keyup", onKeyUp, true);
  window.addEventListener("blur", hide);
  window.addEventListener("pointerdown", hide, true);
  window.addEventListener("contextmenu", hide, true);
  document.addEventListener("visibilitychange", onVisibilityChange);
}

function detach() {
  if (!listening || typeof window === "undefined") return;
  listening = false;
  hide();
  window.removeEventListener("keydown", onKeyDown, true);
  window.removeEventListener("keyup", onKeyUp, true);
  window.removeEventListener("blur", hide);
  window.removeEventListener("pointerdown", hide, true);
  window.removeEventListener("contextmenu", hide, true);
  document.removeEventListener("visibilitychange", onVisibilityChange);
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  subscribers += 1;

  if (subscribers === 1) attach();

  return () => {
    listeners.delete(listener);
    subscribers -= 1;

    if (subscribers === 0) detach();
  };
}

export function useShortcutHints(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => visible,
    () => false,
  );
}
