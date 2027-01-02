import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  allowsAutoFocus,
  beginChatVisit,
  canClaimChatVisitFocus,
  claimChatVisitFocus,
  consumeChatVisitFocus,
  currentChatVisit,
  installInputFocusTracking,
} from "./input-focus";

class StubElement {
  tagName: string;
  isContentEditable: boolean;

  constructor(tagName: string, isContentEditable = false) {
    this.tagName = tagName;
    this.isContentEditable = isContentEditable;
  }
}

type StubEvent = {
  pointerType?: string;
  key?: string;
  isComposing?: boolean;
  keyCode?: number;
  target?: StubElement | null;
};

function stubEnvironment({ coarse = false }: { coarse?: boolean } = {}) {
  const listeners = new Map<string, Set<(event: StubEvent) => void>>();

  const doc = {
    addEventListener(type: string, fn: (event: StubEvent) => void) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: (event: StubEvent) => void) {
      listeners.get(type)?.delete(fn);
    },
    dispatch(type: string, event: StubEvent = {}) {
      for (const fn of listeners.get(type) ?? []) fn(event);
    },
  };

  vi.stubGlobal("HTMLElement", StubElement);
  vi.stubGlobal("document", doc);
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === "(pointer: coarse)" ? coarse : false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }));

  return doc;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

test("blocks auto-focus on coarse-pointer or native touch hosts regardless of width", () => {
  const doc = stubEnvironment({ coarse: true });
  const stopCoarse = installInputFocusTracking();
  expect(allowsAutoFocus()).toBe(false);
  // Explicit mouse pointer on a coarse-primary hybrid device (e.g. tablet with trackpad) re-enables desktop focus.
  doc.dispatch("pointerdown", { pointerType: "mouse" });
  expect(allowsAutoFocus()).toBe(true);
  doc.dispatch("pointerdown", { pointerType: "touch" });
  expect(allowsAutoFocus()).toBe(false);
  stopCoarse();

  stubEnvironment({ coarse: false });
  const stopHost = installInputFocusTracking({ isHostTouch: () => true });
  expect(allowsAutoFocus()).toBe(false);
  stopHost();
});

test("tracks touch vs mouse/keyboard modality on hybrid fine-pointer touchscreens", () => {
  const doc = stubEnvironment({ coarse: false });
  const stop = installInputFocusTracking();

  try {
    expect(allowsAutoFocus()).toBe(true);

    doc.dispatch("pointerdown", { pointerType: "touch" });
    expect(allowsAutoFocus()).toBe(false);

    doc.dispatch("pointerdown", { pointerType: "mouse" });
    expect(allowsAutoFocus()).toBe(true);

    doc.dispatch("pointerdown", { pointerType: "pen" });
    expect(allowsAutoFocus()).toBe(false);

    doc.dispatch("keydown", { key: "Enter", isComposing: false, keyCode: 13 });
    expect(allowsAutoFocus()).toBe(true);

    doc.dispatch("touchstart");
    expect(allowsAutoFocus()).toBe(false);
  } finally {
    stop();
  }
});

test("visit lifecycle cancels on user interaction, claims once, and rejects stale visit IDs", () => {
  const doc = stubEnvironment({ coarse: false });
  const stop = installInputFocusTracking();

  try {
    const first = beginChatVisit();
    expect(currentChatVisit()).toBe(first);
    expect(canClaimChatVisitFocus(first)).toBe(true);

    // Modifier-only keys do not cancel a pending chat visit.
    doc.dispatch("keydown", { key: "Shift", isComposing: false, keyCode: 16 });
    expect(canClaimChatVisitFocus(first)).toBe(true);

    // A non-editable focusin (e.g. Base UI returning focus to a closed popover trigger) does not cancel.
    doc.dispatch("focusin", { target: new StubElement("BUTTON") });
    expect(canClaimChatVisitFocus(first)).toBe(true);

    // An editable focusin cancels pending visit focus so auto-focus never steals from active inputs.
    doc.dispatch("focusin", { target: new StubElement("INPUT") });
    expect(canClaimChatVisitFocus(first)).toBe(false);

    // A fresh visit can claim once and prevents duplicate claims on reconnect/remount.
    const fresh = beginChatVisit();
    expect(claimChatVisitFocus(fresh)).toBe(true);
    expect(claimChatVisitFocus(fresh)).toBe(false);

    // A new navigation visit starts fresh; user interaction during async loading cancels it.
    const second = beginChatVisit();
    expect(canClaimChatVisitFocus(fresh)).toBe(false);
    expect(canClaimChatVisitFocus(second)).toBe(true);

    doc.dispatch("pointerdown", { pointerType: "mouse" });
    expect(canClaimChatVisitFocus(second)).toBe(false);
    expect(claimChatVisitFocus(second)).toBe(false);

    // Consuming a visit explicitly also prevents subsequent claims.
    const third = beginChatVisit();
    consumeChatVisitFocus(third);
    expect(claimChatVisitFocus(third)).toBe(false);
  } finally {
    stop();
  }
});
