import { expect, test } from "vite-plus/test";
import type { Session } from "../api/generated/types.gen";
import {
  stepSessionCycle,
  switcherCycleTargets,
  switcherRowStatus,
  switcherTaskAttentionMap,
  switcherTime,
  type SwitcherCycleSnapshot,
} from "./session-switcher";

function session(id: number, extra: Partial<Session> = {}): Session {
  return {
    id,
    channel: "web",
    main: false,
    runnerEditable: false,
    cwd: "",
    title: `Session ${id}`,
    createdAt: 0,
    updatedAt: id * 100,
    busy: false,
    settings: {},
    ...extra,
  };
}

test("Event Sessions stay out of keyboard cycling", () => {
  // SAFETY: Model the raw channel value if an Event Session reaches the ordinary list.
  const events = session(2, { channel: "event" as Session["channel"], title: "Build events" });
  const rows = [session(1), events];

  expect(
    switcherCycleTargets("default", "main", [{ botId: "default", id: 2, title: events.title, at: 1 }], rows, {
      now: 0,
    }),
  ).toEqual(["main", 1]);
});

test("session status distinguishes a Task review from a Task that needs attention", () => {
  const attention = switcherTaskAttentionMap([{ key: "T-1", status: "in_review" }], [{ key: "T-2" }]);
  expect(
    switcherRowStatus({ ...session(1), botId: "default", taskKey: "T-1" }, "idle", false, attention)?.label,
  ).toBe("In review");
  expect(
    switcherRowStatus({ ...session(2), botId: "default", taskKey: "T-2" }, "idle", false, attention)?.label,
  ).toBe("Needs you");
});

test("cycles across three same-Bot sessions without ping-ponging or crossing Bots", () => {
  const now = new Date(2026, 11, 22, 12).getTime();

  const botSessions = [
    session(10, { title: "Session A", updatedAt: 100 }),
    session(20, { title: "Session B", updatedAt: 200 }),
    session(30, { title: "Session C", updatedAt: 300 }),
    session(40, { title: "Cross-bot child", botId: "other", updatedAt: 400 }),
  ];

  // Recents include another Bot's visit mixed in between.
  let recents = [
    { botId: "alpha", id: 30, title: "Session C", at: 400 },
    { botId: "other", id: 99, title: "Other Bot", at: 350 },
    { botId: "alpha", id: 20, title: "Session B", at: 300 },
    { botId: "alpha", id: 10, title: "Session A", at: 200 },
  ];

  const buildOrder = (current: "main" | number) =>
    switcherCycleTargets("alpha", current, recents, botSessions, { now });

  expect(buildOrder(30)).toEqual([30, 20, 10, "main"]);

  let snapshot: SwitcherCycleSnapshot | null = null;

  // Step 1 from C -> B; simulate visit reordering recents so B moves to front.
  const first = stepSessionCycle(snapshot, "alpha", 30, 1, () => buildOrder(30));
  expect(first?.target).toBe(20);
  snapshot = first!.next;
  recents = [{ botId: "alpha", id: 20, title: "Session B", at: 500 }, ...recents.filter((r) => r.id !== 20)];

  // Step 2 from B -> reaches A (third session) instead of bouncing back to C.
  const second = stepSessionCycle(snapshot, "alpha", 20, 1, () => buildOrder(20));
  expect(second?.target).toBe(10);
  snapshot = second!.next;
  recents = [{ botId: "alpha", id: 10, title: "Session A", at: 600 }, ...recents.filter((r) => r.id !== 10)];

  // Reverse step from A -> returns to B.
  const back = stepSessionCycle(snapshot, "alpha", 10, -1, () => buildOrder(10));
  expect(back?.target).toBe(20);

  // Manual navigation to Main breaks the old cycle snapshot and starts fresh.
  const afterManual = stepSessionCycle(back!.next, "alpha", "main", 1, () => buildOrder("main"));
  expect(afterManual?.target).toBe(10);
});

test("formats short relative times and local calendar dates", () => {
  const now = new Date(2026, 11, 22, 12).getTime();

  expect(switcherTime(now - 59_000, now)).toBe("Now");
  expect(switcherTime(now - 60_000, now)).toBe("1m");
  expect(switcherTime(now - 60 * 60_000, now)).toBe("1h");
  expect(switcherTime(new Date(2026, 11, 21, 8).getTime(), now)).toBe("Yesterday");
  expect(switcherTime(new Date(2026, 11, 20, 12).getTime(), now)).toBe("Dec 20");
});
