import { describe, expect, it } from "vite-plus/test";
import { taskRunnerConfig } from "./task-runner-fields";

describe("Task Runner settings", () => {
  it("uses the Bot default when the form has hidden Runner values", () => {
    const form = new FormData();

    form.set("hostId", "builder");
    expect(taskRunnerConfig("default", form)).toBeUndefined();
  });

  it("keeps the existing Runner and its workspace", () => {
    const form = new FormData();

    form.set("runnerId", "builder");
    form.set("cwd", " /home/dex/workspace ");
    expect(taskRunnerConfig("existing", form)).toEqual({
      mode: "existing",
      runnerId: "builder",
      cwd: "/home/dex/workspace",
    });
  });

  it("keeps all collaborator choices and zero idle stop", () => {
    const form = new FormData();

    form.set("hostId", "builder");
    form.set("idleStopMinutes", "0");
    form.append("collaboratorBotIds", "reviewer");
    form.append("collaboratorBotIds", "coder");
    expect(taskRunnerConfig("create_docker", form)).toMatchObject({
      mode: "create_docker",
      hostId: "builder",
      idleStopMinutes: 0,
      collaboratorBotIds: ["reviewer", "coder"],
    });
  });
});
