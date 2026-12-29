import type { InstructionDraft } from "./app-state";
import { useBotId } from "./bot-scope";
import { useMutation } from "@tanstack/react-query";
import { saveBot } from "./bot";
import { instructionChanges, useApp } from "./app-state";

export const instructionsLimit = 96000;

/** The unsaved draft differs from what the bot runs with. */
export function instructionsDirty(draft: InstructionDraft | null, saved: InstructionDraft | undefined) {
  return Object.keys(instructionChanges(draft, saved)).length > 0;
}

export function useInstructions(saved: InstructionDraft) {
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

  function edit(value: string) {
    const next: InstructionDraft = { ...draft, instructions: value };

    // A pending write can turn a return to the old value into a new edit.
    const writing = save.isPending && save.variables.instructions !== undefined;

    if (!writing && value === (saved.instructions ?? "")) delete next.instructions;
    setDraft(Object.keys(next).length > 0 ? next : null);
  }

  const changes = instructionChanges(draft, saved);

  return {
    text: { ...saved, ...draft },
    changes,
    dirty: Object.keys(changes).length > 0,
    edit,
    setDraft,
    save,
  };
}
