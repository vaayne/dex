import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { SourceEventRow } from "./source";

test("the Owner sees event text literally and can follow only a safe HTTPS link", () => {
  const event = {
    type: "feed.entry",
    changeKey: "entry-1",
    objects: [],
    occurredAt: 1760000000000,
    title: "<img src=x onerror=alert(1)>",
    summary: "[Run a tool](javascript:alert(1))",
  };

  const unsafe = renderToStaticMarkup(<SourceEventRow event={{ ...event, url: "javascript:alert(1)" }} />);
  expect(unsafe).toContain("&lt;img");
  expect(unsafe).toContain(event.summary);
  expect(unsafe).not.toContain("<img");
  expect(unsafe).not.toContain("href=");

  const safe = renderToStaticMarkup(
    <SourceEventRow event={{ ...event, url: "https://example.com/entry" }} />,
  );

  expect(safe).toContain('href="https://example.com/entry"');
  expect(safe).toContain('rel="noreferrer"');
});

test("the Owner can open the exact Artifact version from an event", async () => {
  const event = {
    type: "feed.entry",
    changeKey: "entry-1",
    objects: [],
    occurredAt: 1760000000000,
    artifacts: [{ id: "report", version: 3, title: "Weekly report" }],
  };

  const router = createRouter({
    routeTree: createRootRoute({ component: () => <SourceEventRow event={event} /> }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();
  const html = renderToStaticMarkup(<RouterProvider router={router} />);

  expect(html).toContain("Weekly report");
  expect(html).toContain("/artifacts?artifact=report&amp;version=3");
});
