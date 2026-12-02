import { afterEach, expect, test, vi } from "vite-plus/test";
import { putMainSessionDraft, sessionDraftEvent, takeMainSessionDraft } from "./session-draft";

afterEach(() => vi.unstubAllGlobals());

test("a share passes text and files to the matching Main composer once", () => {
  const page = new EventTarget();
  vi.stubGlobal("window", page);
  let events = 0;
  page.addEventListener(sessionDraftEvent, () => events++);
  const file = new File(["file contents"], "report.pdf", { type: "application/pdf" });

  putMainSessionDraft("first-bot", "First share", [file]);
  putMainSessionDraft("first-bot", "Second share", []);
  expect(events).toBe(2);
  expect(takeMainSessionDraft("other-bot")).toBeUndefined();
  expect(takeMainSessionDraft("first-bot")).toEqual({ text: "First share\n\nSecond share", files: [file] });
  expect(takeMainSessionDraft("first-bot")).toBeUndefined();
});
