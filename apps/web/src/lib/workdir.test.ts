import { expect, test } from "vite-plus/test";
import { effectiveSessionCwd, effectiveSessionRunner } from "./workdir";

test("a Session uses a complete location from one source", () => {
  const projectWorkdir = { runnerId: "mac", path: "/repo" };
  const session = { cwd: "", projectWorkdir };
  expect(effectiveSessionRunner(session)).toBe("mac");
  expect(effectiveSessionCwd(session)).toBe("/repo");
  expect(effectiveSessionCwd({ ...session, runnerId: "local" })).toBe("");
  expect(effectiveSessionRunner({ ...session, cwd: "/tmp" })).toBe("local");
  expect(effectiveSessionRunner({ cwd: "" })).toBe("local");
});
