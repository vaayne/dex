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
  [undefined, "NEEDS YOU · QUESTION"],
  ["tool", "NEEDS YOU · APPROVE TOOL CALL"],
  ["archive", "NEEDS YOU · ARCHIVE BOT"],
] as const)("an open %s question asks the user to choose", (action, title) => {
  const html = render({ ...base, status: "open", action });

  expect(html).toContain(title);
  expect(html).toContain("Blue");
  expect(html).toContain('aria-label="Other answer"');
  expect(html).not.toContain("You answered");
});

test.each([undefined, "tool", "archive"] as const)(
  "an answered %s question shows the answer without asking again or guessing the queue",
  (action) => {
    // Given an answer that control saved. The card can stay while the answer waits or runs.
    const html = render({
      ...base,
      status: "answered",
      answer: "Blue",
      action,
      outcome: action ? "dex: Approved." : undefined,
    });

    // Then the card shows the answer, and no longer asks for the user or claims a queue position.
    expect(html).not.toContain("NEEDS YOU");
    expect(html).not.toContain("Queued");
    expect(html).toContain("ANSWERED");
    expect(html).toContain("You answered: </span>Blue");
    expect(html).not.toContain('aria-label="Other answer"');

    if (action) expect(html).toContain("Approved.");
  },
);
