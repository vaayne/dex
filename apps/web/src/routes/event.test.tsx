import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { EventDeliveryRow } from "./event";

test("the Owner sees event text literally and can follow only a safe HTTPS link", () => {
  const event = {
    type: "feed.entry",
    changeKey: "entry-1",
    objects: [],
    occurredAt: 1760000000000,
    title: "<img src=x onerror=alert(1)>",
    summary: "[Run a tool](javascript:alert(1))",
  };

  const unsafe = renderToStaticMarkup(<EventDeliveryRow event={{ ...event, url: "javascript:alert(1)" }} />);
  expect(unsafe).toContain("&lt;img");
  expect(unsafe).toContain(event.summary);
  expect(unsafe).not.toContain("<img");
  expect(unsafe).not.toContain("href=");

  const safe = renderToStaticMarkup(
    <EventDeliveryRow event={{ ...event, url: "https://example.com/entry" }} />,
  );

  expect(safe).toContain('href="https://example.com/entry"');
  expect(safe).toContain('rel="noreferrer"');
});
