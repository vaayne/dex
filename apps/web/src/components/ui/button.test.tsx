import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { Button } from "./button";

test("Button exposes Spectrum emphasis for every variant", () => {
  const variants = [
    ["accent", "accent"],
    ["default", "primary"],
    ["secondary", "secondary"],
    ["outline", "outline"],
    ["ghost", "quiet"],
    ["destructive", "negative"],
    ["link", "link"],
  ] as const;

  for (const [variant, emphasis] of variants) {
    const html = renderToStaticMarkup(<Button variant={variant}>Action</Button>);
    expect(html).toContain('data-slot="button"');
    expect(html).toContain(`data-emphasis="${emphasis}"`);
  }
});
