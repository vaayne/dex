import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement, type ComponentProps } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { Composer, resolveEnterSendMode } from "./composer";

function render(props: Partial<ComponentProps<typeof Composer>>) {
  const composer = createElement(Composer, {
    text: "A draft",
    visible: true,
    running: false,
    stoppable: false,
    pending: false,
    sendPaused: false,
    placeholder: "Message Dex",
    onTextChange: () => {},
    onSend: async () => {},
    onStop: () => {},
    ...props,
  });

  return renderToStaticMarkup(createElement(QueryClientProvider, { client: new QueryClient() }, composer));
}

test("the card includes session controls and their toggle only when available", () => {
  const controls = createElement("button", { type: "button" }, "Session location");
  const markup = render({ controls });

  expect(markup).toMatch(/<form\b.*Session location.*<\/form>/);
  expect(markup).toContain('aria-label="Session settings"');
  expect(render({})).not.toContain('aria-label="Session settings"');
});

test("session settings follow the draft, collapse on narrow panes, and show inline on wide panes", () => {
  // Given a draft and session controls.
  const controls = createElement("button", { type: "button" }, "Session location");
  const markup = render({ controls });

  // Then the toggle reports its collapsed state on narrow panes and the settings panel starts hidden there.
  expect(markup).toContain('aria-expanded="false"');
  const region = /<div[^>]*data-slot="collapsible-content"[^>]*>/.exec(markup)?.[0] ?? "";
  expect(region).toContain(" hidden");

  // And the settings follow the text box in reading order, stay behind the toggle on narrow panes,
  // and render inline on wide desktop composer cards (Stitch layout).
  expect(markup.indexOf("<textarea")).toBeLessThan(markup.indexOf("Session location"));
  expect(markup).not.toContain("order-first");
  expect(markup).toContain("@lg/composer:hidden");
  expect(markup).toContain("@lg/composer:flex");
});

test.each([
  ["idle", {}, ["Send message"]],
  ["running with a draft", { running: true, stoppable: true }, ["Steer this run", "Choose when to send"]],
  [
    "running with queue only",
    { running: true, stoppable: true, queueOnly: true },
    ["Queue message", "More run actions"],
  ],
  ["stoppable without a draft", { running: true, stoppable: true, text: "" }, ["Stop run"]],
] as const)("the composer shows the right actions when %s", (_state, props, labels) => {
  // Given a draft and run state, when the composer renders.
  const markup = render(props);

  // Then the send or stop action has the expected accessible name.
  for (const label of labels) expect(markup).toContain(`aria-label="${label}"`);
});

test.each([
  ["steer", { running: false, queueOnly: false, alternate: false }, "followUp"],
  ["steer", { running: false, queueOnly: false, alternate: true }, "followUp"],
  ["steer", { running: true, queueOnly: false, alternate: false }, "steer"],
  ["steer", { running: true, queueOnly: false, alternate: true }, "followUp"],
  ["followUp", { running: true, queueOnly: false, alternate: false }, "followUp"],
  ["followUp", { running: true, queueOnly: false, alternate: true }, "steer"],
  ["steer", { running: true, queueOnly: true, alternate: true }, "followUp"],
] as const)("resolveEnterSendMode(%s, %o) returns %s", (mode, state, expected) => {
  expect(resolveEnterSendMode(mode, state)).toBe(expected);
});
