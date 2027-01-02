import { afterAll, beforeAll, beforeEach, describe, expect, test } from "vite-plus/test";
import type { Bot, Project, Runner, TaskDetail, TaskSession, TaskSummary } from "../api/generated/types.gen";
import { taskWorkdirAvailability } from "./task-detail";
import {
  startBackend,
  startBrowserHarness,
  type BackendHandle,
  type BrowserHarness,
} from "../../tests/unit/browser-harness";

const bot: Bot = {
  id: "coder",
  name: "Coder",
  provider: "faux",
  modelId: "echo",
  thinkingLevel: "",
  fallbackProvider: "",
  fallbackModelId: "",
  instructions: "",
};

const project: Project = {
  id: "p1",
  name: "Dex",
  icon: "",
  description: "",
  instructions: "",
  workdir: { runnerId: "local", path: "/home/user/dex" },
  mainSessionId: 10,
  createdAt: 1,
  updatedAt: 1,
};

const sshRunner: Runner = {
  id: "ssh-1",
  name: "Build Runner",
  kind: "ssh",
  config: { host: "build.local" },
  secretSet: false,
  createdAt: 1,
  updatedAt: 1,
};

function makeTask(overrides: Partial<TaskSummary> = {}): TaskSummary {
  return {
    id: "task-1",
    key: "T-1",
    number: 1,
    title: "Pin a working environment",
    status: "ready",
    assigneeBotId: "coder",
    ownerBotId: "default",
    revision: 1,
    blocked: false,
    blockerCount: 0,
    createdAt: 1,
    updatedAt: 2,
    ...overrides,
  };
}

function makeDetail(task: TaskSummary, sessions: TaskSession[] = []): TaskDetail {
  return {
    task,
    entries: [],
    sessions,
    blockers: [],
    questions: [],
    links: [],
  };
}

let backend: BackendHandle;
let harness: BrowserHarness;

beforeAll(async () => {
  backend = await startBackend({
    bots: [bot],
    templates: [],
    botRunners: [
      { id: "local", name: "Local", kind: "local", default: true, status: "available" },
      { id: "ssh-1", name: "Build Runner", kind: "ssh", default: false, status: "available" },
    ],
    runners: [sshRunner],
    projects: [project],
    tasks: {},
    contextDetails: {},
    busyTaskKeys: new Set(),
  });
  harness = await startBrowserHarness(backend.origin);
}, 30000);

afterAll(async () => {
  await harness?.close();
  await backend?.close();
});

beforeEach(() => {
  backend.state.tasks = {};
  backend.state.busyTaskKeys.clear();
  backend.requests.length = 0;
});

describe("taskWorkdirAvailability", () => {
  test("allows ready Tasks without live work and gates clearing on linked sessions", () => {
    expect(taskWorkdirAvailability(makeTask(), [])).toEqual({
      disabled: false,
      reason: undefined,
      clearable: true,
    });
    expect(taskWorkdirAvailability(makeTask({ responsibleSessionId: 42 }), []).clearable).toBe(false);
    expect(
      taskWorkdirAvailability(makeTask(), [
        { sessionId: 41, botId: "coder", botName: "Coder", title: "Prior", linkedAt: 1, state: "completed" },
      ]).clearable,
    ).toBe(false);
  });

  test("disables closed Tasks and Tasks with running work", () => {
    expect(taskWorkdirAvailability(makeTask({ status: "done" }), []).reason).toContain("Closed Tasks");
    expect(taskWorkdirAvailability(makeTask({ status: "cancelled" }), []).disabled).toBe(true);
    expect(
      taskWorkdirAvailability(makeTask({ status: "in_progress", workState: "working" }), []).disabled,
    ).toBe(true);
    expect(
      taskWorkdirAvailability(makeTask({ status: "in_review" }), [
        { sessionId: 42, botId: "coder", botName: "Coder", title: "Fork", linkedAt: 1, state: "running" },
      ]).disabled,
    ).toBe(true);
    expect(
      taskWorkdirAvailability(
        makeTask({
          status: "in_progress",
          work: { decisions: 1, workers: 0, queued: 0, processes: 0, monitors: 0 },
        }),
        [],
      ).disabled,
    ).toBe(true);
  });
});

describe("Task working environment UI", () => {
  test("displays pinned Runner · path, Runner only, Project default, and Not pinned yet", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(makeTask({ workdir: { runnerId: "ssh-1", path: "/srv/worktrees/t-1" } })),
      "T-2": makeDetail(makeTask({ key: "T-2", number: 2, workdir: { runnerId: "local", path: "" } })),
      "T-3": makeDetail(makeTask({ key: "T-3", number: 3, projectId: "p1" })),
      "T-4": makeDetail(makeTask({ key: "T-4", number: 4 })),
    };

    async function checkLabel(key: string, label: string) {
      const { page, close } = await harness.open({ kind: "task-detail", taskKey: key });

      try {
        const trigger = page.getByRole("button", { name: `Task working environment: ${label}` });

        await trigger.waitFor();
        await expect.poll(() => trigger.innerText()).toContain(label);
      } finally {
        await close();
      }
    }

    await checkLabel("T-1", "Build Runner · /srv/worktrees/t-1");
    await checkLabel("T-2", "Local");
    await checkLabel("T-3", "Project default");
    await checkLabel("T-4", "Not pinned yet");
  }, 30000);

  test("pins a ready Task via WorkdirDialog using PATCH and If-Match revision only", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(makeTask({ projectId: "p1" })),
    };
    const { page, close } = await harness.open({ kind: "task-detail", taskKey: "T-1" });

    try {
      await page.getByRole("button", { name: "Task working environment: Project default" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByRole("heading", { name: "Task working environment" }).waitFor();

      await dialog.locator("select#workdir-runner").selectOption("ssh-1");
      await dialog.getByLabel("Directory path", { exact: true }).fill("  /srv/worktrees/t-1  ");
      await dialog.getByRole("button", { name: "Apply", exact: true }).click();

      await expect
        .poll(() =>
          page
            .getByRole("button", { name: "Task working environment: Build Runner · /srv/worktrees/t-1" })
            .count(),
        )
        .toBe(1);
      await expect.poll(() => dialog.count()).toBe(0);

      const patches = backend.requests.filter((r) => r.method === "PATCH" && r.url === "/api/tasks/T-1");
      expect(patches).toHaveLength(1);
      expect(String(patches[0]!.headers["if-match"])).toBe("1");
      expect(patches[0]!.body).toEqual({
        workdir: { runnerId: "ssh-1", path: "/srv/worktrees/t-1" },
      });
    } finally {
      await close();
    }
  }, 30000);

  test("clears an unstarted ready Task pin with empty runnerId and path", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(makeTask({ workdir: { runnerId: "local", path: "/tmp/work" } })),
    };
    const { page, close } = await harness.open({ kind: "task-detail", taskKey: "T-1" });

    try {
      await page.getByRole("button", { name: "Task working environment: Local · /tmp/work" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByRole("button", { name: "Clear pin" }).click();

      await page.getByRole("button", { name: "Task working environment: Not pinned yet" }).waitFor();

      const patches = backend.requests.filter((r) => r.method === "PATCH" && r.url === "/api/tasks/T-1");
      expect(patches).toHaveLength(1);
      expect(String(patches[0]!.headers["if-match"])).toBe("1");
      expect(patches[0]!.body).toEqual({ workdir: { runnerId: "", path: "" } });
      expect(backend.state.tasks["T-1"]!.task.workdir).toBeUndefined();
    } finally {
      await close();
    }
  }, 30000);

  test("locks Runner for a Task with a responsible session and allows path updates without clearing", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(
        makeTask({
          status: "in_review",
          responsibleSessionId: 42,
          workdir: { runnerId: "ssh-1", path: "/srv/repo" },
          workState: "needs_attention",
        }),
        [
          {
            sessionId: 42,
            botId: "coder",
            botName: "Coder",
            title: "Delivery",
            linkedAt: 1,
            state: "completed",
          },
        ],
      ),
    };
    const { page, close } = await harness.open({ kind: "task-detail", taskKey: "T-1" });

    try {
      await page.getByRole("button", { name: "Task working environment: Build Runner · /srv/repo" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByText("Stop delivery before changing the Task Runner.").waitFor();
      expect(await dialog.locator("select#workdir-runner").count()).toBe(0);
      expect(await dialog.getByRole("button", { name: "Clear pin" }).count()).toBe(0);

      await dialog.getByLabel("Directory path", { exact: true }).fill("/srv/repo-review");
      await dialog.getByRole("button", { name: "Apply", exact: true }).click();

      await page
        .getByRole("button", { name: "Task working environment: Build Runner · /srv/repo-review" })
        .waitFor();
      expect(backend.state.tasks["T-1"]!.task.workdir).toEqual({
        runnerId: "ssh-1",
        path: "/srv/repo-review",
      });
    } finally {
      await close();
    }
  }, 30000);

  test("disables editing with a visible reason for closed or running Tasks", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(makeTask({ status: "done" })),
      "T-2": makeDetail(makeTask({ key: "T-2", status: "in_progress", workState: "working" })),
    };

    const first = await harness.open({ kind: "task-detail", taskKey: "T-1" });

    try {
      const button = first.page.getByRole("button", { name: /Task working environment:/ });
      await button.waitFor();
      expect(await button.isDisabled()).toBe(true);
      await first.page.getByText("Closed Tasks keep their working environment read-only.").waitFor();
    } finally {
      await first.close();
    }

    const second = await harness.open({ kind: "task-detail", taskKey: "T-2" });

    try {
      const button = second.page.getByRole("button", { name: /Task working environment:/ });
      await button.waitFor();
      expect(await button.isDisabled()).toBe(true);
      await second.page
        .getByText("Stop running work before changing the Task working environment.")
        .waitFor();
    } finally {
      await second.close();
    }
  }, 30000);

  test("surfaces backend 409 busy errors and 412 revision conflicts inside the dialog and recovers", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(makeTask()),
    };
    backend.state.busyTaskKeys.add("T-1");
    const { page, close } = await harness.open({ kind: "task-detail", taskKey: "T-1" });

    try {
      await page.getByRole("button", { name: "Task working environment: Not pinned yet" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByLabel("Directory path", { exact: true }).fill("/tmp/busy");
      await dialog.getByRole("button", { name: "Apply", exact: true }).click();

      await expect
        .poll(() => dialog.getByRole("alert").allTextContents())
        .toEqual([expect.stringContaining("Task is running. Stop it first.")]);
      expect(await dialog.count()).toBe(1);

      backend.state.busyTaskKeys.clear();
      backend.state.tasks["T-1"]!.task.revision = 2;
      backend.state.tasks["T-1"]!.task.workdir = { runnerId: "local", path: "/tmp/concurrent" };

      await dialog.getByRole("button", { name: "Apply", exact: true }).click();
      await expect
        .poll(() => dialog.getByRole("alert").allTextContents())
        .toEqual([
          expect.stringContaining("This task changed before your update (latest: Local · /tmp/concurrent)"),
        ]);

      await dialog.getByRole("button", { name: "Apply", exact: true }).click();
      await page.getByRole("button", { name: "Task working environment: Local · /tmp/busy" }).waitFor();

      const patches = backend.requests.filter((r) => r.method === "PATCH" && r.url === "/api/tasks/T-1");
      expect(patches.map((p) => String(p.headers["if-match"]))).toEqual(["1", "1", "2"]);
    } finally {
      await close();
    }
  }, 30000);

  test("pins the opened Task revision even after background refresh so concurrent updates return 412", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(makeTask({ revision: 1, workdir: { runnerId: "local", path: "/tmp/initial" } })),
    };
    const { page, close } = await harness.open({ kind: "task-detail", taskKey: "T-1" });

    try {
      await page.getByRole("button", { name: "Task working environment: Local · /tmp/initial" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByLabel("Directory path", { exact: true }).fill("/tmp/stale-edit");

      // Simulate another window updating the Task and triggering a background refresh while the dialog stays open.
      backend.state.tasks["T-1"]!.task.revision = 2;
      backend.state.tasks["T-1"]!.task.workdir = { runnerId: "local", path: "/tmp/from-other-window" };
      await page.evaluate(() => window.dexTestInvalidateQueries?.());
      await expect
        .poll(() => backend.requests.filter((r) => r.method === "GET" && r.url === "/api/tasks/T-1").length)
        .toBeGreaterThanOrEqual(2);

      // Submitting must still send If-Match: 1 (the revision when opened), triggering 412 instead of overwriting.
      await dialog.getByRole("button", { name: "Apply", exact: true }).click();
      await expect
        .poll(() => dialog.getByRole("alert").allTextContents())
        .toEqual([
          expect.stringContaining(
            "This task changed before your update (latest: Local · /tmp/from-other-window)",
          ),
        ]);

      const patches = backend.requests.filter((r) => r.method === "PATCH" && r.url === "/api/tasks/T-1");
      expect(patches.map((p) => String(p.headers["if-match"]))).toEqual(["1"]);
    } finally {
      await close();
    }
  }, 30000);

  test("renders Task working environment and dialog without horizontal overflow on mobile dark", async () => {
    backend.state.tasks = {
      "T-1": makeDetail(
        makeTask({
          workdir: {
            runnerId: "ssh-1",
            path: "/srv/workspaces/example/worktrees/extremely-long-task-branch-name",
          },
        }),
      ),
    };

    const { page, close } = await harness.open(
      { kind: "task-detail", taskKey: "T-1" },
      { viewport: { width: 390, height: 844 }, colorScheme: "dark" },
    );

    try {
      const button = page.getByRole("button", { name: /Task working environment: Build Runner/ });
      await button.waitFor();
      await button.click();
      await page.getByRole("dialog").getByRole("heading", { name: "Task working environment" }).waitFor();

      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth > window.innerWidth + 1,
      );

      expect(overflow).toBe(false);
    } finally {
      await close();
    }
  }, 30000);
});
