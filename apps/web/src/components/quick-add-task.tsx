import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { createTask } from "../api/generated/sdk.gen";
import type { Bot, TaskCreate } from "../api/generated/types.gen";
import { invalidateTasks } from "../lib/change-stream";
import { playHaptic } from "../lib/native-host";
import { collaboratorHint, taskRunnerWorkdir, useTaskDockerHosts } from "../lib/task-ephemeral-runner";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";
import { Field, Input, Select } from "./form";
import { Button } from "./ui/button";
import { Switch } from "./ui/switch";

export function QuickAddTask({
  bot,
  bots,
  selectionActive = false,
  withDialog = false,
  initialNewTask,
  onInitialNewTaskConsumed,
  onCreated,
}: {
  bot?: string;
  bots: Bot[];
  selectionActive?: boolean;
  withDialog?: boolean;
  initialNewTask?: "ephemeral";
  onInitialNewTaskConsumed?: () => void;
  onCreated?: () => void;
}) {
  const [title, setTitle] = useState("");
  const [selected, setSelected] = useState("");
  const [dialog, setDialog] = useState(() => Boolean(withDialog && initialNewTask));
  const [initialEphemeral, setInitialEphemeral] = useState(() => initialNewTask === "ephemeral");
  const trigger = useRef<HTMLButtonElement>(null);
  const client = useQueryClient();
  const assigneeBotId = selected || bots.find((item) => item.id === bot)?.id || bots[0]?.id || "";

  useEffect(() => {
    if (!withDialog || !initialNewTask) return;

    onInitialNewTaskConsumed?.();
  }, [withDialog, initialNewTask, onInitialNewTaskConsumed]);

  const create = useMutation({
    mutationFn: (body: TaskCreate) => createTask({ body, throwOnError: true }),
    onSuccess: async () => {
      setTitle("");
      setDialog(false);
      setInitialEphemeral(false);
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
            submit({ title: title.trim(), assigneeBotId, status: "ready" });
          }
        }}
      >
        {withDialog ? (
          <Button
            ref={trigger}
            type="button"
            size="icon-sm"
            variant="ghost"
            aria-label="New task"
            aria-haspopup="dialog"
            className="-ml-2 shrink-0 max-sm:size-11 pointer-coarse:size-11"
            onClick={() => {
              if (create.isPending) return;

              create.reset();
              setInitialEphemeral(false);
              setDialog(true);
            }}
          >
            <Plus />
          </Button>
        ) : (
          <Plus className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        )}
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
      {dialog ? (
        <NewTaskDialog
          bots={bots}
          initialTitle={title}
          initialAssignee={assigneeBotId}
          initialEphemeral={initialEphemeral}
          pending={create.isPending}
          error={create.error}
          finalFocus={trigger}
          onClose={() => {
            create.reset();
            setDialog(false);
            setInitialEphemeral(false);
          }}
          onSubmit={submit}
        />
      ) : create.error ? (
        <Failure title="Could not create task" error={create.error} />
      ) : null}
    </div>
  );

  function submit(body: TaskCreate) {
    playHaptic("medium");
    create.mutate(body);
  }
}

function NewTaskDialog({
  bots,
  initialTitle,
  initialAssignee,
  initialEphemeral = false,
  pending,
  error,
  finalFocus,
  onClose,
  onSubmit,
}: {
  bots: Bot[];
  initialTitle: string;
  initialAssignee: string;
  initialEphemeral?: boolean;
  pending: boolean;
  error: unknown;
  finalFocus: React.RefObject<HTMLButtonElement | null>;
  onClose: () => void;
  onSubmit: (body: TaskCreate) => void;
}) {
  const formId = useId();
  const [title, setTitle] = useState(initialTitle);
  const [selected, setAssignee] = useState(initialAssignee);
  const assigneeBotId = bots.find((bot) => bot.id === selected)?.id ?? bots[0]?.id ?? "";
  const [enabled, setEnabled] = useState(initialEphemeral);
  const hosts = useTaskDockerHosts();

  const configuredHosts =
    hosts.isFetchedAfterMount && hosts.isSuccess && !hosts.isFetching ? hosts.data : undefined;

  if (configuredHosts === null && enabled) setEnabled(false);

  const canSubmit = title.trim() && assigneeBotId && !pending && (!enabled || Boolean(configuredHosts));

  const choices = bots.filter((bot) => bot.id !== assigneeBotId);
  const switchLabel = "Run in ephemeral Docker container";

  return (
    <AdaptiveOverlay
      title="New task"
      pending={pending}
      finalFocus={finalFocus}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={pending} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form={formId} disabled={!canSubmit}>
            Create task
          </Button>
        </>
      }
    >
      <form
        id={formId}
        onSubmit={(event) => {
          event.preventDefault();

          if (!canSubmit) return;

          const fields = new FormData(event.currentTarget);
          const workdir = String(fields.get("workdir") ?? "").trim();
          const collaboratorBotIds = fields.getAll("collaborator").map(String);
          onSubmit({
            title: title.trim(),
            assigneeBotId,
            status: "ready",
            ephemeralRunner: enabled
              ? { enabled: true, workdir: workdir || undefined, collaboratorBotIds }
              : undefined,
          });
        }}
      >
        <fieldset disabled={pending} className="min-w-0 space-y-3">
          <Field label="Task title">
            {({ id }) => (
              <Input
                id={id}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
                maxLength={160}
              />
            )}
          </Field>
          <Field label="Assignee Bot">
            {({ id }) => (
              <Select id={id} value={assigneeBotId} onChange={(event) => setAssignee(event.target.value)}>
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    {bot.name}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          {hosts.isError ? (
            <Failure
              title="Could not check Docker hosts"
              error={hosts.error}
              retry={() => void hosts.refetch()}
            >
              {enabled ? (
                <Button type="button" size="xs" variant="secondary" onClick={() => setEnabled(false)}>
                  Turn off ephemeral container
                </Button>
              ) : null}
            </Failure>
          ) : null}
          {configuredHosts ? (
            <div className="space-y-3 border-t border-border pt-3">
              <label className="flex min-h-11 items-center justify-between gap-3 text-sm font-medium">
                {switchLabel}
                <Switch
                  checked={enabled}
                  onCheckedChange={setEnabled}
                  aria-label={switchLabel}
                  disabled={pending}
                />
              </label>
              {enabled ? (
                <>
                  {!configuredHosts.length ? (
                    <p className="text-sm text-muted-foreground">
                      Configure a Docker host in{" "}
                      <Link to="/settings/runners" className="underline" onClick={onClose}>
                        Settings → Runners
                      </Link>{" "}
                      before starting delivery.
                    </p>
                  ) : null}
                  <Field label="Workdir">
                    {({ id }) => (
                      <Input id={id} name="workdir" defaultValue={taskRunnerWorkdir} className="font-mono" />
                    )}
                  </Field>
                  <fieldset className="min-w-0">
                    <legend className="text-xs font-medium">Collaborators</legend>
                    <p className="mt-1 text-xs text-muted-foreground">{collaboratorHint}</p>
                    {choices.map((bot) => (
                      <label key={bot.id} className="flex min-h-9 items-center gap-2 text-sm dex-touch-row">
                        <input
                          type="checkbox"
                          name="collaborator"
                          value={bot.id}
                          className="size-4 shrink-0 accent-primary"
                        />
                        <span className="wrap-anywhere">{bot.name}</span>
                      </label>
                    ))}
                    {choices.length === 0 ? (
                      <p className="mt-2 text-sm text-muted-foreground">No other Bots available.</p>
                    ) : null}
                  </fieldset>
                </>
              ) : null}
            </div>
          ) : null}
        </fieldset>
      </form>
      {error ? <Failure title="Could not create task" error={error} /> : null}
    </AdaptiveOverlay>
  );
}
