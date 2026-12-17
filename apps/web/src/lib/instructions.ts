import type { InstructionDraft } from "./app-state";
import { useBotId } from "./bot-scope";
import { useMutation } from "@tanstack/react-query";
import { saveBot } from "./bot";
import { useApp } from "./app-state";

export const instructionsLimit = 32000;

/** The unsaved draft differs from what the bot runs with. */
export function instructionsDirty(draft: InstructionDraft | null, saved: InstructionDraft | undefined) {
  return (
    draft !== null &&
    (draft.instructions !== saved?.instructions ||
      (draft.mainInstructions ?? "") !== (saved?.mainInstructions ?? "") ||
      (draft.workInstructions ?? "") !== (saved?.workInstructions ?? ""))
  );
}

/**
 * The instructions draft and its save. The draft lives in app state, so the editor keeps it when
 * the page changes or the side panel closes.
 */
export function useInstructions({ instructions, mainInstructions, workInstructions }: InstructionDraft) {
  const saved = { instructions, mainInstructions, workInstructions };
  const botId = useBotId();
  const { draft, setDraft, settleDraft, notify } = useApp();

  const save = useMutation({
    mutationFn: (value: InstructionDraft) => saveBot(botId, (bot) => ({ ...bot, ...value })),
    onSuccess: (_, value) => {
      // Edits typed during the save stay as a new draft, also when they were typed on a new visit
      // to this page.
      const kept = settleDraft(value);

      notify(
        kept
          ? "Instructions saved. Your later edits are still an unsaved draft."
          : "Instructions saved. They apply from the next message.",
      );
    },
  });

  return { text: draft ?? saved, dirty: instructionsDirty(draft, saved), setDraft, save };
}
