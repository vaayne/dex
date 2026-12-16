import { createElement, type ComponentProps } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { Composer, resolveEnterSendMode } from "./composer";

function render(props: Partial<ComponentProps<typeof Composer>>) {
  return renderToStaticMarkup(
    createElement(Composer, {
      text: "A draft",
      running: false,
      stoppable: false,
      pending: false,
      placeholder: "Message Dex",
      onTextChange: () => {},
      onSend: async () => {},
      onStop: () => {},
      ...props,
    }),
  );
}

test("the card includes session controls and their compact toggle only when available", () => {
  const controls = createElement("button", { type: "button" }, "Session location");
  const markup = render({ controls });

  expect(markup).toMatch(/<form\b.*Session location.*<\/form>/);
  expect(markup).toContain('aria-label="Session settings"');
  expect(render({})).not.toContain('aria-label="Session settings"');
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
