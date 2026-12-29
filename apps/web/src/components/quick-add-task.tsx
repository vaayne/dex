import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { createTask } from "../api/generated/sdk.gen";
import type { Bot } from "../api/generated/types.gen";
import { invalidateTasks } from "../lib/change-stream";
import { playHaptic } from "../lib/native-host";
import { Failure } from "./feedback";
import { Button } from "./ui/button";

export function QuickAddTask({
  bot,
  bots,
  selectionActive = false,
  onCreated,
}: {
  bot?: string;
  bots: Bot[];
  selectionActive?: boolean;
  onCreated?: () => void;
}) {
  const [title, setTitle] = useState("");
  const [selected, setSelected] = useState("");
  const client = useQueryClient();
  const assigneeBotId = selected || bots.find((item) => item.id === bot)?.id || bots[0]?.id || "";

  const create = useMutation({
    mutationFn: () =>
      createTask({
        body: { title: title.trim(), assigneeBotId, status: "ready" },
        throwOnError: true,
      }),
    onSuccess: async () => {
      setTitle("");
      await invalidateTasks(client);
      onCreated?.();
    },
  });

  const canSubmit = Boolean(assigneeBotId && title.trim() && !create.isPending);

  return (
    <div className="space-y-2">
      <form
        className="flex items-center gap-2 rounded-dex-field border border-input bg-popover shadow-input px-3 py-1.5 transition-[color,box-shadow,background-color,border-color] hover:border-ring/50 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30"
        onSubmit={(event) => {
          event.preventDefault();

          if (canSubmit) {
            playHaptic("medium");
            create.mutate();
          }
        }}
      >
        <Plus className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        <input
          type="text"
          aria-label="Task title"
          placeholder="New task…"
          value={title}
          maxLength={160}
          disabled={create.isPending}
          onChange={(event) => setTitle(event.target.value)}
          className="h-8 dex-touch-row dex-touch:min-h-dex-target min-w-0 flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground"
        />
        {bots.length > 1 ? (
          <select
            aria-label="Assignee Bot"
            value={assigneeBotId}
            disabled={create.isPending}
            onChange={(event) => setSelected(event.target.value)}
            className="h-8 dex-touch-row dex-touch:min-h-dex-target max-w-36 shrink-0 truncate rounded-dex-row border border-input bg-background px-2 text-xs text-muted-foreground transition-colors outline-none hover:border-ring/50 hover:text-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
          >
            {bots.map((choice) => (
              <option key={choice.id} value={choice.id}>
                {choice.name}
              </option>
            ))}
          </select>
        ) : null}
        {title.trim() ? (
          <Button
            type="submit"
            size="xs"
            variant={selectionActive ? "default" : "accent"}
            disabled={!canSubmit}
          >
            Add
          </Button>
        ) : null}
      </form>
      {create.error ? <Failure title="Could not create task" error={create.error} /> : null}
    </div>
  );
}
