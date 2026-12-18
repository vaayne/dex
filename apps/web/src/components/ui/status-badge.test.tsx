import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { StatusBadge, statusBadgeMeta } from "./status-badge";

test("StatusBadge maps task states to labelled semantic tones", () => {
  const html = renderToStaticMarkup(
    <>
      <StatusBadge status="in_progress" />
      <StatusBadge status="done" />
      <StatusBadge status="blocked" />
    </>,
  );

  expect(html).toContain('data-status="in_progress"');
  expect(html).toContain('data-tone="accent"');
  expect(html).toContain(">In progress</span>");
  expect(html).toContain('data-status="done"');
  expect(html).toContain('data-tone="success"');
  expect(html).toContain(">Done</span>");
  expect(html).toContain('data-status="blocked"');
  expect(html).toContain('data-tone="warning"');
});

test("statusBadgeMeta keeps a readable marker for every status", () => {
  for (const status of [
    "ready",
    "in_progress",
    "in_review",
    "done",
    "cancelled",
    "blocked",
    "needs_attention",
    "needs_input",
    "waiting",
    "working",
    "deciding",
    "queued",
    "failed",
    "offline",
    "idle",
  ] as const) {
    expect(statusBadgeMeta(status).marker).toBeTruthy();
  }
});
