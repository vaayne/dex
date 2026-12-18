import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { DesignPreviewPage } from "./design-preview";

test("preview composes shipped primitives with one accent action", () => {
  const html = renderToStaticMarkup(<DesignPreviewPage />);

  expect(html).toContain("Design system preview");
  expect(html).toContain("sidebar");
  expect(html).toContain("muted-foreground");
  expect(html).toContain('data-slot="status-badge"');
  expect(html).toContain('data-emphasis="primary"');

  // The one-primary-action rule holds on the preview screen itself: exactly
  // one accent-emphasis Button specimen, not one per variant row.
  expect(html.split('data-emphasis="accent"').length - 1).toBe(1);
});
