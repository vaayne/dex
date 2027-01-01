import { describe, expect, it } from "vitest";
import type { TaskSummary } from "../api/generated/types.gen";
import {
  waitDescription,
  boardState,
  taskPrimaryStatus,
  briefPreview,
  isLongBrief,
  latestTaskSession,
  nextStatuses,
  partitionBoardTasks,
  sortTimelineNewestFirst,
} from "./tasks";

function makeTask(overrides: Partial<TaskSummary> & Pick<TaskSummary, "key" | "status">): TaskSummary {
  return {
    id: overrides.key,
    number: Number(overrides.key.replace(/\D/g, "")) || 1,
    title: overrides.key,
    assigneeBotId: "default",
    ownerBotId: "default",
    revision: 1,
    blocked: false,
    blockerCount: 0,
    createdAt: 1,
    updatedAt: 1,
    ...overrides,
  };
}

describe("briefPreview", () => {
  it("returns empty string for empty or whitespace-only text", () => {
    expect(briefPreview(undefined)).toBe("");
    expect(briefPreview(null)).toBe("");
    expect(briefPreview("   \n\t  ")).toBe("");
  });

  it("extracts the first non-empty line and collapses whitespace", () => {
    expect(briefPreview("\n  First   line\twith   gaps \nSecond line")).toBe("First line with gaps");
  });
});

describe("isLongBrief", () => {
  it("returns false for empty or short briefs", () => {
    expect(isLongBrief([undefined, "", "   "])).toBe(false);
    expect(isLongBrief(["Short goal", "Two lines\nof criteria"])).toBe(false);
  });

  it("returns true when combined text exceeds 240 characters", () => {
    expect(isLongBrief(["a".repeat(240)])).toBe(false);
    expect(isLongBrief(["a".repeat(241)])).toBe(true);
    expect(isLongBrief(["a".repeat(130), "b".repeat(120)])).toBe(true);
  });

  it("returns true when total lines across brief parts exceed 4", () => {
    expect(isLongBrief(["1\n2\n3\n4"])).toBe(false);
    expect(isLongBrief(["1\n2\n3\n4\n5"])).toBe(true);
    expect(isLongBrief(["1\n2", "3\n4", "5"])).toBe(true);
  });
});

describe("sortTimelineNewestFirst", () => {
  it("sorts entries by seq descending without mutating the input", () => {
    const input = [
      { id: "a", seq: 1 },
      { id: "c", seq: 3 },
      { id: "b", seq: 2 },
    ];

    const sorted = sortTimelineNewestFirst(input);

    expect(sorted.map((item) => item.id)).toEqual(["c", "b", "a"]);
    expect(input.map((item) => item.id)).toEqual(["a", "c", "b"]);
  });
});

describe("boardState", () => {
  it("keeps stalled work visible while a dependency is pending", () => {
    const task = makeTask({
      key: "T-1",
      status: "in_progress",
      blocked: true,
      workState: "working",
      attentionReason: "stalled",
    });

    expect(taskPrimaryStatus(task).label).toBe("Running · Stalled");
    expect(partitionBoardTasks([task]).inProgress).toEqual([task]);
  });

  it("maps the 7 stored TaskWorkState values into 5 Board labels", () => {
    expect(boardState("working")).toBe("Running");
    expect(boardState("deciding")).toBe("Running");
    expect(boardState("queued")).toBe("Queued");
    expect(boardState("needs_input")).toBe("Blocked");
    expect(boardState("waiting")).toBe("Blocked");
    expect(boardState("review")).toBe("In review");
    expect(boardState("needs_attention")).toBe("Needs attention");
  });
});

describe("partitionBoardTasks", () => {
  it("routes all in_review and needs_attention tasks to Needs you", () => {
    const tasks = [
      makeTask({ key: "T-1", status: "in_review" }),
      makeTask({ key: "T-2", status: "in_review", workState: "needs_attention", blocked: true }),
      makeTask({ key: "T-5", status: "in_progress", workState: "needs_attention" }),
      makeTask({ key: "T-6", status: "in_progress", workState: "working" }),
    ];

    const groups = partitionBoardTasks(tasks);

    expect(groups.inReview.map((t) => t.key)).toEqual(["T-1", "T-2"]);
    expect(groups.needsAttention.map((t) => t.key)).toEqual(["T-5"]);
    expect(groups.inProgress.map((t) => t.key)).toEqual(["T-6"]);
  });

  it("groups waiting tasks separately from active and ready tasks", () => {
    const tasks = [
      makeTask({ key: "T-1", status: "in_progress", workState: "working" }),
      makeTask({ key: "T-2", status: "in_progress", blocked: true, workState: "waiting" }),
      makeTask({ key: "T-5", status: "ready" }),
      makeTask({ key: "T-7", status: "in_progress", blocked: true, workState: "queued" }),
      makeTask({ key: "T-8", status: "done" }),
      makeTask({ key: "T-9", status: "cancelled" }),
    ];

    const groups = partitionBoardTasks(tasks);

    expect(groups.inProgress.map((t) => t.key)).toEqual(["T-1", "T-7"]);
    expect(groups.waiting.map((t) => t.key)).toEqual(["T-2"]);
    expect(groups.upNextReady.map((t) => t.key)).toEqual(["T-5"]);
    expect(groups.completed.map((t) => t.key)).toEqual(["T-8", "T-9"]);
  });
});

it("shows each wait and the next external check on the card", () => {
  const external = {
    kind: "wait" as const,
    reason: "Maintainer review",
    check: true,
    intervalSeconds: 43200,
    nextCheckAt: 100000,
    checkError: "GitHub returned HTTP 503",
  };

  const task = makeTask({
    key: "T-10",
    status: "in_progress",
    blocked: true,
    workState: "waiting",
    blockers: [external, { kind: "question" }, { kind: "wait", eventType: "success" }],
  });

  expect(taskPrimaryStatus(task).label).toBe("Waiting");
  expect(waitDescription({ kind: "wait", reason: "Review" })).toBe("Review");
  expect(waitDescription({ kind: "wait", reason: "Review", expiresAt: 10000 })).toContain("Review · Expires");
  expect(waitDescription(external)).toContain("Maintainer review · Every 12 h · Next check");
  expect(waitDescription(external)).toContain("GitHub returned HTTP 503");
});

describe("nextStatuses", () => {
  it("allows closing ready, in_progress, and in_review tasks directly to done", () => {
    expect(nextStatuses("in_progress")).toEqual(["ready", "done", "cancelled"]);
    expect(nextStatuses("ready")).toContain("done");
    expect(nextStatuses("in_review")).toEqual(["done", "cancelled"]);
  });
});

describe("latestTaskSession", () => {
  it("returns the last entry from ascending linked sessions", () => {
    expect(latestTaskSession([])).toBeUndefined();
    expect(
      latestTaskSession([
        { sessionId: 10, botId: "a", botName: "A", title: "First", linkedAt: 1, state: "completed" },
        { sessionId: 20, botId: "b", botName: "B", title: "Latest", linkedAt: 2, state: "completed" },
      ]),
    ).toMatchObject({ sessionId: 20, botId: "b" });
  });
});
