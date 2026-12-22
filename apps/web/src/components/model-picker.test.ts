import { expect, test } from "vite-plus/test";
import type { Model, Settings } from "../api/generated/types.gen";
import {
  defaultExpandedProviders,
  formatContextWindow,
  modelGroups,
  resolveThinkingLevel,
  searchModelGroups,
} from "./model-picker";

const model = (provider: string, id: string, extra: Partial<Model> = {}): Model => ({
  provider,
  id,
  name: id,
  reasoning: false,
  input: ["text"],
  thinkingLevels: [],
  ...extra,
});

const settings = (ids: string[]): Settings => ({
  builtins: [],
  apis: {},
  quietHours: { start: "", end: "", timezone: "" },
  providers: ids.map((id) => ({
    id,
    name: id === "openai" ? "OpenAI" : id,
    api: "",
    baseUrl: "",
    keySet: false,
    models: [],
  })),
});

test("groups every provider and searches by model or provider name or ID", () => {
  const groups = modelGroups(settings(["openai", "Empty"]), [
    model("faux", "test"),
    model("openai", "zoo"),
    model("openai", "gpt", { name: "GPT model" }),
  ]);

  expect(groups.map(({ id, models }) => [id, models.map((m) => m.id)])).toEqual([
    ["Empty", []],
    ["faux", ["test"]],
    ["openai", ["gpt", "zoo"]],
  ]);
  expect(searchModelGroups(groups, "  GPT ").map(({ models }) => models.map((m) => m.id))).toEqual([["gpt"]]);
  expect(searchModelGroups(groups, "openai").map(({ models }) => models.map((m) => m.id))).toEqual([
    ["gpt", "zoo"],
  ]);
  expect(searchModelGroups(groups, "unlisted")).toEqual([]);
});

test("formats model context window sizes", () => {
  expect([undefined, 0, 512, 128_000, 400_000, 1_000_000, 1_500_000].map(formatContextWindow)).toEqual([
    undefined,
    undefined,
    "512",
    "128K",
    "400K",
    "1M",
    "1.5M",
  ]);
});

test("keeps compatible thinking effort and falls back to default for other models", () => {
  const reasoning = model("faux", "think", { reasoning: true, thinkingLevels: ["low", "high"] });

  expect(resolveThinkingLevel(reasoning, "high")).toBe("high");
  expect(resolveThinkingLevel(reasoning, "medium")).toBe("");
  expect(resolveThinkingLevel(model("faux", "echo"), "high")).toBe("");
});

test("opens only the active or first provider when more than three providers are listed", () => {
  const providers = modelGroups(settings(["A", "B", "C", "D"]), []);

  expect(defaultExpandedProviders(providers.slice(0, 3), "B")).toEqual(["A", "B", "C"]);
  expect(defaultExpandedProviders(providers, "B")).toEqual(["B"]);
  expect(defaultExpandedProviders(providers)).toEqual(["A"]);
  expect(defaultExpandedProviders(providers, "removed")).toEqual(["A"]);
});
