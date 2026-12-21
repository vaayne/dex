import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { QuestionCard } from "./question-card";

function render(question: SessionQuestion) {
  return renderToStaticMarkup(
    createElement(QuestionCard, {
      question,
      pending: false,
      stoppable: true,
      answer: () => {},
      onStop: () => {},
      onToggleComposer: () => {},
    }),
  );
}

const base = { id: "q1", text: "Which color should the bot use?", options: ["Blue", "Green"] };

test.each([
  [undefined, "Needs you · Question"],
  ["tool", "Needs you · Approve tool call"],
  ["delete", "Needs you · Delete bot"],
] as const)("an open %s question asks the user to choose", (action, title) => {
  const html = render({ ...base, status: "open", action });

  expect(html).toContain(title);
  expect(html).toContain("Blue");
  expect(html).toContain('aria-label="Other answer"');
});

test("TestUserCanReadTheDangerousApprovalOption", () => {
  // Given a tool approval, when the user reads its first option,
  const html = render({ ...base, status: "open", action: "tool", options: ["Approve", "Deny"] });
  const approve = html.match(/<button[^>]*data-emphasis="negative"[^>]*>.*?<\/button>/)?.[0];

  // then the button keeps its danger semantics and uses the paired colors.
  expect(approve).toContain("Approve");
  expect(approve).toContain(" text-red ");
  expect(approve).toContain(" bg-red-tint ");
  expect(approve).toContain(" dark:hover:bg-red-tint ");
  expect(approve).toContain(" text-inherit");
});

test("TestUserSeesConfirmationAfterSavingAnAnswer", () => {
  // Given a question whose answer control has saved,
  // when the card shows the receipt before it closes,
  const html = render({ ...base, status: "answered", answer: "Blue" });

  // then the region reports the save and contains no question or controls.
  expect(html).toContain('aria-label="Question from the bot"');
  expect(html).toMatch(/role="status"[^>]*>Answer saved</);
  expect(html).toContain("dex-question-exit");
  expect(html).not.toContain(base.text);
  expect(html).not.toMatch(/<(button|input|form)\b/);
});
