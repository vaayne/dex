import { useId, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { createTask, updateTask } from "../api/generated/sdk.gen";
import type { Bot, TaskCreate } from "../api/generated/types.gen";
import { invalidateTasks } from "../lib/change-stream";
import { playHaptic } from "../lib/native-host";
import { TaskRunnerFields, taskRunnerConfig, type TaskRunnerMode } from "./task-runner-fields";
import { Failure } from "./feedback";
import { Button } from "./ui/button";

export function QuickAddTask({
  bot,
  bots,
  selectionActive = false,
  configureRunner = false,
  onCreated,
}: {
  bot?: string;
  bots: Bot[];
  selectionActive?: boolean;
  configureRunner?: boolean;
  onCreated?: () => void;
}) {
  const [title, setTitle] = useState("");
  const [selected, setSelected] = useState("");
  const client = useQueryClient();
  const runnerFields = useId();
  const [runnerOpen, setRunnerOpen] = useState(false);
  const [startFailure, setStartFailure] = useState<{ key: string; error: unknown } | null>(null);
  const [mode, setMode] = useState<TaskRunnerMode>("default");
  const assigneeBotId = selected || bots.find((item) => item.id === bot)?.id || bots[0]?.id || "";

  const create = useMutation({
    mutationFn: (body: TaskCreate) =>
      createTask({
        body,
        throwOnError: true,
      }),
    onSuccess: async ({ data }) => {
      if (data.startError) setStartFailure({ key: data.key, error: data.startError });
      setTitle("");
      setRunnerOpen(false);
      setMode("default");
      await invalidateTasks(client);
      onCreated?.();
    },
  });

  const retryStart = useMutation({
    mutationFn: (key: string) =>
      updateTask({ path: { taskKey: key }, body: { status: "in_progress" }, throwOnError: true }),
    onSuccess: async () => {
      setStartFailure(null);
      await invalidateTasks(client);
    },
    onError: (error, key) => setStartFailure({ key, error }),
  });

  const canSubmit = Boolean(assigneeBotId && title.trim() && !create.isPending && !retryStart.isPending);

  return (
    <div className="space-y-2">
      <form
        className="space-y-2"
        onSubmit={(event) => {
          event.preventDefault();

          if (canSubmit) {
            playHaptic("medium");
            const form = new FormData(event.currentTarget);

            create.mutate({
              title: title.trim(),
              assigneeBotId,
              status: form.get("status") === "in_progress" ? "in_progress" : "ready",
              runnerConfig: taskRunnerConfig(runnerOpen ? mode : "default", form),
            });
          }
        }}
      >
        <div className="flex items-center gap-2 rounded-xl border border-border bg-popover shadow-inset-card px-3 py-1.5 transition-[border-color,box-shadow] hover:border-ring/50 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30">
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
          {bots.length > 0 ? (
            <select
              aria-label="Assignee Bot"
              value={assigneeBotId}
              disabled={create.isPending}
              onChange={(event) => setSelected(event.target.value)}
              className="h-8 dex-touch-row dex-touch:min-h-dex-target max-w-36 shrink-0 truncate rounded-md border border-input bg-background px-2 text-xs text-muted-foreground transition-colors outline-none hover:border-ring/50 hover:text-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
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
        </div>
        {configureRunner ? (
          <Button
            type="button"
            variant="outline"
            aria-expanded={runnerOpen}
            aria-controls={runnerFields}
            disabled={create.isPending}
            onClick={() => setRunnerOpen(!runnerOpen)}
          >
            Runner settings
          </Button>
        ) : null}
        {runnerOpen ? (
          <div id={runnerFields} className="rounded-xl border border-border bg-card p-3">
            <TaskRunnerFields
              bots={bots}
              assignee={assigneeBotId}
              mode={mode}
              setMode={setMode}
              disabled={create.isPending}
            />
          </div>
        ) : null}
      </form>
      {create.error ? <Failure title="Could not create task" error={create.error} /> : null}
      {startFailure ? (
        <Failure title={`Task ${startFailure.key} was saved. Start failed.`} error={startFailure.error}>
          <Button
            type="button"
            size="xs"
            variant="secondary"
            className="mt-1"
            disabled={retryStart.isPending || create.isPending}
            onClick={() => retryStart.mutate(startFailure.key)}
          >
            Retry Start
          </Button>
        </Failure>
      ) : null}
    </div>
  );
}
