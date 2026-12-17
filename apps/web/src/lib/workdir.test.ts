import { expect, test } from "vite-plus/test";
import type { Bot, Session } from "../api/generated/types.gen";
import { effectiveSessionCwd, effectiveSessionRunner, workdirStartPath, workdirSummary } from "./workdir";

const bot = (workdir: Bot["workdir"]): Pick<Bot, "workdir"> => ({ workdir });

const session = (fields: Partial<Pick<Session, "cwd" | "runnerId">> = {}) => ({
  cwd: "",
  runnerId: "",
  ...fields,
});

test("a session that follows its bot inherits the bot workdir", () => {
  expect(effectiveSessionRunner(session(), bot({ runnerId: "mac", path: "/repo" }))).toBe("mac");
  expect(effectiveSessionCwd(session(), bot({ runnerId: "mac", path: "/repo" }))).toBe("/repo");
  // Without a path the session runs in the Bot workspace of the Runner.
  expect(effectiveSessionCwd(session(), bot({ runnerId: "mac", path: "" }))).toBe("");
  // Without a Runner the bot uses Local.
  expect(effectiveSessionRunner(session(), bot({ runnerId: "", path: "/repo" }))).toBe("local");
});

test("a session project overrides the bot workdir path", () => {
  const followed = session({ cwd: "/own" });
  expect(effectiveSessionCwd(followed, bot({ runnerId: "mac", path: "/repo" }))).toBe("/own");
  // Cleared project returns to the inherited path.
  expect(effectiveSessionCwd(session({ cwd: "" }), bot({ runnerId: "mac", path: "/repo" }))).toBe("/repo");
});

test("an explicit session Runner keeps its own project and never inherits the bot path", () => {
  const explicit = session({ runnerId: "mac" });
  expect(effectiveSessionRunner(explicit, bot({ runnerId: "", path: "/repo" }))).toBe("mac");
  expect(effectiveSessionCwd(explicit, bot({ runnerId: "mac", path: "/repo" }))).toBe("");
  expect(
    effectiveSessionCwd(session({ runnerId: "mac", cwd: "/mine" }), bot({ runnerId: "mac", path: "/repo" })),
  ).toBe("/mine");
});

test("workdirSummary names the Runner, the path, or the Bot workspace", () => {
  expect(workdirSummary({ runnerId: "mac", path: "/repo" }, "Mac Mini")).toBe("Mac Mini · /repo");
  expect(workdirSummary({ runnerId: "", path: "" }, "Local")).toBe("Local · Bot workspace");
});

test("the workdir browser keeps its path on its Runner and starts at home on another", () => {
  const workdir = { runnerId: "mac", path: "/repo" };

  expect(workdirStartPath(workdir, "mac")).toBe("/repo");
  expect(workdirStartPath(workdir, "")).toBe("");
  expect(workdirStartPath({ runnerId: "", path: "" }, "")).toBe("");
});

test("the workdir browser keeps its path on its Runner and starts at home on another", () => {
  const workdir = { runnerId: "mac", path: "/repo" };

  expect(workdirStartPath(workdir, "mac")).toBe("/repo");
  expect(workdirStartPath(workdir, "")).toBe("");
  expect(workdirStartPath({ runnerId: "", path: "" }, "")).toBe("");
});
