import { expect, test } from "vite-plus/test";
import type { ModelConfig, ProviderModel } from "../api/generated/types.gen";
import {
  capabilitySummary,
  DEFAULT_CUSTOM_MODEL_CONFIG,
  effectiveModelConfig,
  formatTokenCount,
} from "./provider-models";

test("formatTokenCount and capabilitySummary format model capabilities", () => {
  expect(formatTokenCount(1_000_000)).toBe("1M");
  expect(formatTokenCount(272_000)).toBe("272k");
  expect(formatTokenCount(512)).toBe("512");
  expect(capabilitySummary(DEFAULT_CUSTOM_MODEL_CONFIG)).toBe("272k · Think");
  expect(
    capabilitySummary({
      contextWindow: 1_000_000,
      maxOutputTokens: 128_000,
      reasoning: true,
      input: ["text", "image"],
    }),
  ).toBe("1M · Think · Vision");
});

test("effectiveModelConfig resolves override over listed auto-match over defaults", () => {
  expect(effectiveModelConfig({ id: "custom-a", name: "custom-a" })).toEqual(DEFAULT_CUSTOM_MODEL_CONFIG);

  const listed: ProviderModel = {
    id: "claude-sonnet-5",
    name: "Claude Sonnet 5",
    contextWindow: 1_000_000,
    maxOutputTokens: 128_000,
    reasoning: true,
    input: ["text", "image"],
    matched: true,
  };

  expect(effectiveModelConfig(listed)).toEqual({
    contextWindow: 1_000_000,
    maxOutputTokens: 128_000,
    reasoning: true,
    input: ["text", "image"],
  });

  const override: ModelConfig = {
    contextWindow: 65536,
    maxOutputTokens: 8192,
    reasoning: false,
    input: ["text"],
  };

  expect(effectiveModelConfig(listed, override)).toEqual(override);
});
