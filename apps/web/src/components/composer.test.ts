import { createElement, type ComponentProps } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { Composer, resolveEnterSendMode } from "./composer";
import { resolveRevealedPendingKey } from "../routes/session";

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

test("the card uses a single border without shadow-card and keeps footer outside the form", () => {
  // Given primary controls and quiet footer content.
  const controls = createElement("button", { type: "button" }, "Primary action");
  const footer = createElement("div", null, "Session context");

  // When the composer renders.
  const markup = render({ controls, footer });
  const formEnd = markup.indexOf("</form>");
  const formTag = markup.slice(markup.indexOf("<form"), markup.indexOf(">", markup.indexOf("<form")) + 1);

  // Then the form has no shadow-card and only primary controls stay inside the form.
  expect(formTag).toContain("border-border");
  expect(formTag).not.toContain("shadow-card");
  expect(markup).toMatch(/<form\b.*Primary action.*<\/form><div>Session context<\/div><p\b/);
  expect(markup.slice(0, formEnd)).not.toContain("Session context");
});

test.each([
  ["idle without a draft", { text: "" }, ["Send message"], ["bg-muted"]],
  ["idle with a draft", {}, ["Send message"], ["bg-primary"]],
  [
    "stoppable without a draft",
    { running: true, stoppable: true, text: "" },
    ["Stop run"],
    ["bg-foreground"],
  ],
  [
    "running with a draft",
    { running: true, stoppable: true },
    ["Steer this run", "Choose when to send"],
    [">Steer<", "bg-primary"],
  ],
  [
    "running with queue only",
    { running: true, stoppable: true, queueOnly: true },
    ["Queue message", "More run actions"],
    [">Queue<", "bg-primary"],
  ],
] as const)("the composer shows the right primary action slot when %s", (_state, props, labels, tokens) => {
  // Given a draft and run state, when the composer renders.
  const markup = render(props);

  // Then the send, stop, or split action has the expected accessible names and visual tokens.
  for (const label of labels) expect(markup).toContain(`aria-label="${label}"`);

  for (const token of tokens) expect(markup).toContain(token);
});

test("a blocked split button disables sending while keeping the menu trigger clickable", () => {
  // Given a running session with a draft that is blocked from sending.
  const markup = render({
    running: true,
    stoppable: true,
    text: "Hold on",
    disabledReason: "Saving the Runner…",
  });

  // Then the split container drops to muted, the submit button is disabled, and the menu trigger stays enabled.
  expect(markup).toContain("bg-muted text-muted-foreground");
  expect(markup).toMatch(/<button[^>]*aria-label="Steer this run"[^>]*disabled=""/);
  expect(markup).toMatch(/<button[^>]*aria-label="Choose when to send"[^>]*border-border text-foreground/);
  expect(markup).not.toMatch(/<button[^>]*aria-label="Choose when to send"[^>]*disabled=/);
});

test("resolveEnterSendMode toggles between steer and followUp only when running and steerable", () => {
  expect(resolveEnterSendMode("steer", { running: false, queueOnly: false, alternate: false })).toBe(
    "followUp",
  );
  expect(resolveEnterSendMode("steer", { running: false, queueOnly: false, alternate: true })).toBe(
    "followUp",
  );
  expect(resolveEnterSendMode("steer", { running: true, queueOnly: false, alternate: false })).toBe("steer");
  expect(resolveEnterSendMode("steer", { running: true, queueOnly: false, alternate: true })).toBe(
    "followUp",
  );
  expect(resolveEnterSendMode("followUp", { running: true, queueOnly: false, alternate: false })).toBe(
    "followUp",
  );
  expect(resolveEnterSendMode("followUp", { running: true, queueOnly: false, alternate: true })).toBe(
    "steer",
  );
  expect(resolveEnterSendMode("steer", { running: true, queueOnly: true, alternate: true })).toBe("followUp");
});

test("resolveRevealedPendingKey clears when a pending card disappears so a reappearing card hides composer again", () => {
  // Given the user revealed the composer for question q:1.
  let revealed: string | null = "q:1";

  // While q:1 remains pending, the composer stays revealed.
  revealed = resolveRevealedPendingKey(revealed, "q:1");
  expect(revealed).toBe("q:1");

  // When q:1 disappears, the revealed key resets.
  revealed = resolveRevealedPendingKey(revealed, null);
  expect(revealed).toBeNull();

  // When q:1 reappears (for example after withdrawing an answer), the composer hides again.
  revealed = resolveRevealedPendingKey(revealed, "q:1");
  expect(revealed).toBeNull();
});
