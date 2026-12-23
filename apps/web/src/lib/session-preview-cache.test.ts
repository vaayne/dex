import { beforeEach, describe, expect, test } from "vite-plus/test";
import type { Item } from "../api/generated/types.gen";
import {
  clearAllSessionPreviews,
  deleteSessionPreview,
  getSessionPreview,
  setSessionPreview,
} from "./session-preview-cache";

const user = (id: string, text: string, queued?: boolean): Item =>
  queued ? { kind: "user", id, text, queued: true } : { kind: "user", id, text };

const assistant = (id: string, text: string): Item => ({
  kind: "assistant",
  id,
  text,
});

describe("session preview cache", () => {
  beforeEach(() => {
    clearAllSessionPreviews();
  });

  test("stores confirmed items per bot and session and strips locally queued user items", () => {
    setSessionPreview("default", 1, [
      user("u1", "Hello"),
      assistant("a1", "Hi there"),
      user("q1", "Pending draft", true),
    ]);

    expect(getSessionPreview("default", 1)).toEqual([user("u1", "Hello"), assistant("a1", "Hi there")]);
    expect(getSessionPreview("other", 1)).toBeUndefined();
  });

  test("evicts the least recently used session past capacity 20 and refreshes recency on read", () => {
    for (let id = 1; id <= 20; id++) {
      setSessionPreview("default", id, [user(`u-${id}`, `Msg ${id}`)]);
    }

    // Touch session 1 so session 2 becomes the oldest.
    expect(getSessionPreview("default", 1)).toHaveLength(1);

    setSessionPreview("default", 21, [user("u-21", "Msg 21")]);

    expect(getSessionPreview("default", 1)).toHaveLength(1);
    expect(getSessionPreview("default", 2)).toBeUndefined();
    expect(getSessionPreview("default", 21)).toHaveLength(1);
  });

  test("deletes individual sessions and clears all previews on auth reset", () => {
    setSessionPreview("default", 1, [user("u1", "A")]);
    setSessionPreview("default", 2, [user("u2", "B")]);

    deleteSessionPreview("default", 1);
    expect(getSessionPreview("default", 1)).toBeUndefined();
    expect(getSessionPreview("default", 2)).toHaveLength(1);

    clearAllSessionPreviews();
    expect(getSessionPreview("default", 2)).toBeUndefined();
  });
});
