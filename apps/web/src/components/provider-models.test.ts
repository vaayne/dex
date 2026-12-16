import { expect, test } from "vite-plus/test";
import type { ModelConfig, ProviderModel } from "../api/generated/types.gen";
import {
  capabilitySummary,
  DEFAULT_CUSTOM_MODEL_CONFIG,
  effectiveModelConfig,
  formatTokenCount,
} from "./provider-models";

test("formatTokenCount formats million, thousand, and small token limits", () => {
  expect(formatTokenCount(1_000_000)).toBe("1M");
  expect(formatTokenCount(1_050_000)).toBe("1.1M");
  expect(formatTokenCount(272_000)).toBe("272k");
  expect(formatTokenCount(32_768)).toBe("33k");
  expect(formatTokenCount(512)).toBe("512");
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

test("capabilitySummary formats compact capability badges", () => {
  expect(
    capabilitySummary({
      contextWindow: 272000,
      maxOutputTokens: 32768,
      reasoning: true,
      input: ["text"],
    }),
  ).toBe("272k · Think");

  expect(
    capabilitySummary({
      contextWindow: 1_000_000,
      maxOutputTokens: 128_000,
      reasoning: true,
      input: ["text", "image"],
    }),
  ).toBe("1M · Think · Vision");

  expect(
    capabilitySummary({
      contextWindow: 65536,
      maxOutputTokens: 8192,
      reasoning: false,
      input: ["text"],
    }),
  ).toBe("66k");
});
