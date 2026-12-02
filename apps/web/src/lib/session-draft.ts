// A draft that another page hands to a session's composer. It survives the navigation to that session,
// and the session takes it once. Session storage keeps long drafts out of the URL.
const keyFor = (botId: string, sessionId: number) => `dex-chat-draft:${botId}:${sessionId}`;

export const sessionDraftEvent = "dex-chat-draft";

// Shared files stay in this page. Session storage holds text-only session drafts.
const mainDrafts = new Map<string, { text: string; files: File[] }>();

export function putMainSessionDraft(botId: string, text: string, files: File[]) {
  const pending = mainDrafts.get(botId);

  mainDrafts.set(botId, {
    text: [pending?.text, text].filter(Boolean).join("\n\n"),
    files: [...(pending?.files ?? []), ...files],
  });
  window.dispatchEvent(new Event(sessionDraftEvent));
}

export function takeMainSessionDraft(botId: string) {
  const draft = mainDrafts.get(botId);

  mainDrafts.delete(botId);

  return draft;
}

export function putSessionDraft(botId: string, sessionId: number, text: string) {
  sessionStorage.setItem(keyFor(botId, sessionId), text);
  window.dispatchEvent(new Event(sessionDraftEvent));
}

export function takeSessionDraft(botId: string, sessionId: number) {
  const key = keyFor(botId, sessionId);
  const value = sessionStorage.getItem(key);

  sessionStorage.removeItem(key);

  return value;
}
