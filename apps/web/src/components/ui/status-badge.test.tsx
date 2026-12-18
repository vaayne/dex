import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { StatusBadge, statusBadgeMeta } from "./status-badge";

test("StatusBadge maps task states to semantic tones", () => {
  const html = renderToStaticMarkup(
    <>
      <StatusBadge status="in_progress" />
      <StatusBadge status="done" />
      <StatusBadge status="blocked" />
    </>,
  );

  expect(html).toContain('data-tone="accent"');
  expect(html).toContain('data-tone="positive"');
  expect(html).toContain('data-tone="notice"');
  expect(statusBadgeMeta("done").tone).toBe("positive");
});

test("StatusBadge accepts every declared tone", () => {
  for (const tone of ["neutral", "positive", "notice", "negative", "accent"] as const) {
    expect(renderToStaticMarkup(<StatusBadge status="ready" tone={tone} />)).toContain(`data-tone="${tone}"`);
  }
});
