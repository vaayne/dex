import { expect, test } from "vite-plus/test";
import { findModel } from "../lib/bot";
import type { Model, Settings } from "../api/generated/types.gen";
import {
  defaultExpandedProviders,
  formatContextWindow,
  modelGroups,
  resolveThinkingLevel,
  searchModelGroups,
  shouldCloseOnModelPick,
  thinkingSliderPosition,
  thinkingStopLabel,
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
  providerGroups: [],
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

test("keeps Model Picker open when picking a thinking-capable model", () => {
  const reasoning = model("faux", "think", { reasoning: true, thinkingLevels: ["low", "high"] });
  const plain = model("faux", "echo");

  expect(shouldCloseOnModelPick(reasoning, true)).toBe(false);
  expect(shouldCloseOnModelPick(reasoning, false)).toBe(true);
  expect(shouldCloseOnModelPick(plain, true)).toBe(true);
});

test("maps horizontal pointer coordinates across thinking slider stops and clamps outside bounds", () => {
  const rect = { left: 100, width: 300 };

  expect(thinkingSliderPosition(50, rect, 3)).toEqual({ rawPos: 0, index: 0 });
  expect(thinkingSliderPosition(100, rect, 3)).toEqual({ rawPos: 0, index: 0 });
  expect(thinkingSliderPosition(250, rect, 3)).toEqual({ rawPos: 1, index: 1 });
  expect(thinkingSliderPosition(400, rect, 3)).toEqual({ rawPos: 2, index: 2 });
  expect(thinkingSliderPosition(500, rect, 3)).toEqual({ rawPos: 2, index: 2 });
  expect(thinkingSliderPosition(200, rect, 1)).toEqual({ rawPos: 0, index: 0 });

  expect(thinkingStopLabel("xhigh", 4)).toBe("Extra high");
  expect(thinkingStopLabel("xhigh", 6)).toBe("XHigh");
  expect(thinkingStopLabel("minimal", 6)).toBe("Min");
  expect(thinkingStopLabel("medium", 6)).toBe("Medium");
  expect(thinkingStopLabel("medium", 7)).toBe("Med");
  expect(thinkingStopLabel("high", 6)).toBe("High");
});

test("opens only the active or first provider when more than three providers are listed", () => {
  const providers = modelGroups(settings(["A", "B", "C", "D"]), []);

  expect(defaultExpandedProviders(providers.slice(0, 3), "B")).toEqual(["A", "B", "C"]);
  expect(defaultExpandedProviders(providers, "B")).toEqual(["B"]);
  expect(defaultExpandedProviders(providers)).toEqual(["A"]);
  expect(defaultExpandedProviders(providers, "removed")).toEqual(["A"]);
});

test("shows one runtime group and resolves a saved member to its model", () => {
  const saved = settings(["a", "b", "c"]);
  saved.providerGroups = [{ runtime: "demo", members: ["a", "b"], threshold: 95 }];

  const models = [
    model("a", "shared", { groupRuntime: "demo", groupMembers: ["a", "b"] }),
    model("a", "unique", { groupRuntime: "demo", groupMembers: ["a", "b"], name: "Unique model" }),
    model("c", "shared"),
  ];

  expect(modelGroups(saved, models).map(({ id, name }) => [id, name])).toEqual([
    ["c", "c"],
    ["a", "demo group"],
  ]);
  expect(findModel("b", "unique", models)).toMatchObject({ label: "Unique model", ok: true });
  expect(findModel("c", "unique", models).ok).toBe(false);
});
