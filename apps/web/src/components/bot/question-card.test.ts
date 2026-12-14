import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { QuestionCard } from "./question-card";

function render(question: SessionQuestion, extra?: Partial<Parameters<typeof QuestionCard>[0]>) {
  return renderToStaticMarkup(
    createElement(QuestionCard, {
      question,
      botName: "Dex",
      pending: false,
      answer: () => {},
      ...extra,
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

test("question card renders composer escape hatch and stop button when provided", () => {
  const hiddenHtml = render(
    { ...base, status: "open" },
    { stoppable: true, onStop: () => {}, onToggleComposer: () => {}, composerRevealed: false },
  );

  expect(hiddenHtml).toContain("Stop run");
  expect(hiddenHtml).toContain("Message Dex instead");

  const revealedHtml = render(
    { ...base, status: "open" },
    { stoppable: false, onToggleComposer: () => {}, composerRevealed: true },
  );

  expect(revealedHtml).not.toContain("Stop run");
  expect(revealedHtml).toContain("Hide composer");
});
