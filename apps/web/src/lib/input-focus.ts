import { isEditable } from "./keyboard";

export type InputModality = "unknown" | "touch" | "pointer-fine" | "keyboard";

const MODIFIER_KEYS = new Set(["Shift", "Control", "Alt", "Meta", "CapsLock", "AltGraph"]);

let lastModality: InputModality = "unknown";
let isHostTouchFn: () => boolean = () => false;
let visitId = 1;
let visitCancelled = false;
let visitConsumed = false;

/**
 * Returns true when automatic focus (such as focusing the chat composer on route entry)
 * is appropriate without triggering an unexpected soft keyboard on touch screens.
 */
export function allowsAutoFocus(): boolean {
  if (lastModality === "touch") return false;

  if (lastModality === "pointer-fine") return true;

  return !(isHostTouchFn() || globalThis.matchMedia?.("(pointer: coarse)").matches);
}

/**
 * Starts a fresh chat-visit focus window when navigation commits to a chat route.
 * Any subsequent user interaction before Composer/QuestionCard finishes loading cancels it.
 */
export function beginChatVisit(): number {
  visitId += 1;
  visitCancelled = false;
  visitConsumed = false;

  return visitId;
}

export function currentChatVisit(): number {
  return visitId;
}

/** Checks whether the given (or current) visit may still claim automatic focus. */
export function canClaimChatVisitFocus(targetVisit = visitId): boolean {
  return targetVisit === visitId && !visitCancelled && !visitConsumed && allowsAutoFocus();
}

/** Atomically claims automatic focus for the given (or current) visit at most once. */
export function claimChatVisitFocus(targetVisit = visitId): boolean {
  if (!canClaimChatVisitFocus(targetVisit)) return false;

  visitConsumed = true;

  return true;
}

/** Marks the current visit focus as handled (e.g. skipped on a touch screen). */
export function consumeChatVisitFocus(targetVisit = visitId): void {
  if (targetVisit === visitId) visitConsumed = true;
}

/**
 * Tracks the active input modality and cancels pending chat-visit auto-focus as soon as
 * the user interacts during async route/session loading.
 */
export function installInputFocusTracking(options?: { isHostTouch?: () => boolean }): () => void {
  isHostTouchFn = options?.isHostTouch ?? (() => false);

  const doc = globalThis.document;

  if (!doc) {
    return () => {
      isHostTouchFn = () => false;
    };
  }

  const onPointerDown = (event: PointerEvent) => {
    if (event.pointerType === "touch" || event.pointerType === "pen") lastModality = "touch";
    else if (event.pointerType === "mouse") lastModality = "pointer-fine";

    visitCancelled = true;
  };

  const onTouchStart = () => {
    lastModality = "touch";
    visitCancelled = true;
  };

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.isComposing || event.keyCode === 229 || MODIFIER_KEYS.has(event.key)) return;

    lastModality = "keyboard";
    visitCancelled = true;
  };

  const onFocusIn = (event: FocusEvent) => {
    if (isEditable(event.target)) visitCancelled = true;
  };

  const listenerOptions: AddEventListenerOptions = { capture: true, passive: true };
  doc.addEventListener("pointerdown", onPointerDown, listenerOptions);
  doc.addEventListener("touchstart", onTouchStart, listenerOptions);
  doc.addEventListener("keydown", onKeyDown, listenerOptions);
  doc.addEventListener("focusin", onFocusIn, listenerOptions);

  return () => {
    doc.removeEventListener("pointerdown", onPointerDown, listenerOptions);
    doc.removeEventListener("touchstart", onTouchStart, listenerOptions);
    doc.removeEventListener("keydown", onKeyDown, listenerOptions);
    doc.removeEventListener("focusin", onFocusIn, listenerOptions);
    isHostTouchFn = () => false;
    lastModality = "unknown";
    visitId = 1;
    visitCancelled = false;
    visitConsumed = false;
  };
}
