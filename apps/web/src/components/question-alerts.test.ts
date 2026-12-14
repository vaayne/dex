import { describe, expect, test } from "vite-plus/test";
import type { BoardAttentionSession } from "../api/generated/types.gen";
import { visibleQuestionAlerts } from "./question-alerts";

function sessionWithQuestion(overrides: Partial<BoardAttentionSession>): BoardAttentionSession {
  return {
    botId: "default",
    busy: false,
    id: 1,
    main: false,
    state: "attention",
    title: "Child session",
    question: {
      id: "q-1",
      text: "Continue?",
      options: ["Yes", "No"],
    },
    ...overrides,
  };
}

describe("visibleQuestionAlerts", () => {
  test("hides all alerts on /board", () => {
    const sessions = [
      sessionWithQuestion({ id: 10, question: { id: "q-10", text: "Deploy?", options: ["Yes", "No"] } }),
    ];

    expect(visibleQuestionAlerts(sessions, "/board")).toEqual([]);
  });

  test("hides the active session question and shows concurrent child questions on Main", () => {
    const main = sessionWithQuestion({
      id: 1,
      main: true,
      title: "Dex",
      question: { id: "q-main", text: "Main question?", options: ["A", "B"] },
    });

    const childA = sessionWithQuestion({
      id: 2,
      title: "Child A",
      taskKey: "T-38",
      question: { id: "q-a", text: "Pick A?", options: ["Alpha", "Beta"] },
    });

    const childB = sessionWithQuestion({
      id: 3,
      title: "Child B",
      question: { id: "q-b", text: "Pick B?", options: ["Gamma", "Delta"] },
    });

    const running = sessionWithQuestion({ id: 4, title: "Running", state: "running", question: undefined });

    const onMain = visibleQuestionAlerts([main, childA, childB, running], "/b/default");
    expect(onMain.map((item) => item.question.id)).toEqual(["q-a", "q-b"]);

    const onChildA = visibleQuestionAlerts([main, childA, childB, running], "/b/default/s/2");
    expect(onChildA.map((item) => item.question.id)).toEqual(["q-main", "q-b"]);

    const onSettings = visibleQuestionAlerts([main, childA, childB, running], "/b/default/bot");
    expect(onSettings.map((item) => item.question.id)).toEqual(["q-main", "q-a", "q-b"]);
  });

  test("distinguishes bots with matching main routes", () => {
    const otherBotMain = sessionWithQuestion({
      botId: "coder",
      id: 7,
      main: true,
      title: "Coder",
      question: { id: "q-coder", text: "Approve?", options: ["Yes", "No"] },
    });

    expect(visibleQuestionAlerts([otherBotMain], "/b/default").map((item) => item.question.id)).toEqual([
      "q-coder",
    ]);
    expect(visibleQuestionAlerts([otherBotMain], "/b/coder")).toEqual([]);
  });
});
