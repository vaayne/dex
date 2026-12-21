import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { QuestionCard } from "./question-card";

function render(question: SessionQuestion) {
  return renderToStaticMarkup(createElement(QuestionCard, { question, pending: false, answer: () => {} }));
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

test("TestUserSeesConfirmationAfterSavingAnAnswer", () => {
  // Given a question whose answer control has saved,
  // when the card shows the receipt before it closes,
  const html = render({ ...base, status: "answered", answer: "Blue" });

  // then the user sees the receipt and cannot submit the answer again.
  expect(html).toContain("Answer saved");
  expect(html).toContain("<fieldset disabled");
});
