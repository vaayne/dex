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

test("the card holds primary controls and the settings follow it", () => {
  // Given primary controls and session settings.
  const controls = createElement("button", { type: "button" }, "Primary action");
  const footer = createElement("div", null, "Session context");

  // When the composer renders.
  const markup = render({ controls, footer });

  // Then only the primary controls are inside the form.
  expect(markup).toMatch(/<form\b.*Primary action.*<\/form><div>Session context<\/div><p\b/);
  expect(markup.slice(0, markup.indexOf("</form>"))).not.toContain("Session context");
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
