import { getPrompt } from "../api/generated/sdk.gen";
import type { PromptSummary } from "../api/generated/types.gen";

export async function expandPrompt(prompt: PromptSummary, suffix: string, signal?: AbortSignal) {
  const { data } = await getPrompt({
    path: { promptId: prompt.id },
    cache: "no-store",
    signal,
    throwOnError: true,
  });

  if (data.name !== prompt.name) throw new Error("This Prompt was renamed. Select it again.");

  return data.body + suffix;
}
