import { useSyncExternalStore } from "react";

export type ChatWidth = "centered" | "wide";

export const chatWidthStorageKey = "dex-chat-width";

const listeners = new Set<() => void>();

function readChatWidth(): ChatWidth {
  try {
    return globalThis.localStorage?.getItem(chatWidthStorageKey) === "wide" ? "wide" : "centered";
  } catch {
    return "centered";
  }
}

function writeChatWidth(next: ChatWidth) {
  try {
    globalThis.localStorage?.setItem(chatWidthStorageKey, next);
  } catch {
    // Storage can be blocked in restricted contexts; keep the in-memory DOM state updated.
  }
}

function applyChatWidthAttribute(next: ChatWidth) {
  if (!globalThis.document) return;

  if (next === "wide") document.documentElement.dataset.chatWidth = "wide";
  else delete document.documentElement.dataset.chatWidth;
}

function notifyListeners() {
  listeners.forEach((listener) => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);

  return () => listeners.delete(listener);
}

// main.tsx calls this before React renders so wide-mode users do not see a layout shift.
export function applySavedChatWidth() {
  applyChatWidthAttribute(readChatWidth());
}

export function getChatWidth(): ChatWidth {
  return readChatWidth();
}

export function useChatWidth(): ChatWidth {
  return useSyncExternalStore(subscribe, readChatWidth, readChatWidth);
}

export function setChatWidth(next: ChatWidth) {
  writeChatWidth(next);
  applyChatWidthAttribute(next);
  notifyListeners();
}

export function toggleChatWidth() {
  setChatWidth(readChatWidth() === "wide" ? "centered" : "wide");
}
