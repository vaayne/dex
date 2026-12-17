import { expect, test } from "vite-plus/test";
import type { Bot } from "../api/generated/types.gen";
import { reassignedBot } from "./bot";

const bot = (runnerId: string, path: string): Bot => ({
  id: "default",
  name: "Dex",
  provider: "faux",
  modelId: "echo",
  thinkingLevel: "off",
  fallbackProvider: "",
  fallbackModelId: "",
  instructions: "",
  workdir: { runnerId, path },
});

test("a Bot that used a removed Runner moves to the target Runner with its Bot workspace", () => {
  const moved = reassignedBot(bot("mac", "/repo"), "mac", "");

  expect(moved.workdir).toEqual({ runnerId: "", path: "" });
  expect(moved.modelId).toBe("echo");
  expect(reassignedBot(bot("mac", "/repo"), "mac", "builder").workdir).toEqual({
    runnerId: "builder",
    path: "",
  });
});

test("reassigning leaves a Bot that uses another Runner unchanged", () => {
  const other = bot("builder", "/repo");

  expect(reassignedBot(other, "mac", "local")).toBe(other);
});
