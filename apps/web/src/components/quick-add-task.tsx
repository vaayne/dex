import { useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { createTask } from "../api/generated/sdk.gen";
import type { Bot, TaskCreate } from "../api/generated/types.gen";
import { invalidateTasks } from "../lib/change-stream";
import { playHaptic } from "../lib/native-host";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";
import { Field, Input, Select } from "./form";
import { Button } from "./ui/button";

export function QuickAddTask({
  projectId,
  bot,
  requireTarget = false,
  bots,
  selectionActive = false,
  withDialog = false,
  header = false,
  triggerContainer,
  onCreated,
}: {
  projectId?: string;
  bot?: string;
  requireTarget?: boolean;
  bots: Bot[];
  selectionActive?: boolean;
  withDialog?: boolean;
  header?: boolean;
  triggerContainer?: HTMLElement | null;
  onCreated?: () => void;
}) {
  const [title, setTitle] = useState("");
  const [selected, setSelected] = useState("");
  const [dialog, setDialog] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const client = useQueryClient();

  const assigneeBotId = requireTarget
    ? (bots.find((item) => item.id === (selected || bot))?.id ?? "")
    : selected || bots.find((item) => item.id === bot)?.id || bots[0]?.id || "";

  const create = useMutation({
    mutationFn: (body: TaskCreate) => createTask({ body, throwOnError: true }),
    onSuccess: async () => {
      setTitle("");
      setDialog(false);
      await invalidateTasks(client);
      onCreated?.();
    },
  });

  const canSubmit = Boolean(assigneeBotId && title.trim() && !create.isPending);

  const triggerButton = (
    <Button
      ref={trigger}
      type="button"
      size="icon-sm"
      variant="ghost"
      aria-label="New task"
      aria-haspopup="dialog"
      className={header ? "size-11" : "-ml-2 shrink-0 max-sm:size-11 pointer-coarse:size-11"}
      onClick={() => {
        if (create.isPending) return;

        create.reset();
        setDialog(true);
      }}
    >
      <Plus />
    </Button>
  );

  return (
    <div className={triggerContainer ? "contents" : "space-y-2"}>
      {header ? (
        // Move only the button so resizing keeps both drafts and the open dialog mounted.
        triggerContainer ? (
          createPortal(triggerButton, triggerContainer)
        ) : (
          triggerButton
        )
      ) : (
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
            triggerButton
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
          {bots.length > 1 || (!assigneeBotId && requireTarget) ? (
            <select
              aria-label="Assignee Bot"
              value={assigneeBotId}
              disabled={create.isPending}
              onChange={(event) => setSelected(event.target.value)}
              className="h-8 dex-touch-row dex-touch:min-h-dex-target max-w-36 shrink-0 truncate rounded-dex-row border border-input bg-background px-2 text-xs text-muted-foreground transition-colors outline-none hover:border-ring/50 hover:text-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
            >
              {!assigneeBotId ? (
                <option value="" disabled>
                  Choose Bot
                </option>
              ) : null}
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
      )}
      {dialog ? (
        <NewTaskDialog
          bots={bots}
          focusTitle={!!triggerContainer}
          initialTitle={title}
          initialAssignee={assigneeBotId}
          pending={create.isPending}
          error={create.error}
          finalFocus={trigger}
          onClose={() => {
            create.reset();
            setDialog(false);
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
    create.mutate({ ...body, projectId });
  }
}

function NewTaskDialog({
  bots,
  focusTitle,
  initialTitle,
  initialAssignee,
  pending,
  error,
  finalFocus,
  onClose,
  onSubmit,
}: {
  bots: Bot[];
  focusTitle: boolean;
  initialTitle: string;
  initialAssignee: string;
  pending: boolean;
  error: unknown;
  finalFocus: React.RefObject<HTMLButtonElement | null>;
  onClose: () => void;
  onSubmit: (body: TaskCreate) => void;
}) {
  const formId = useId();
  const titleRef = useRef<HTMLInputElement>(null);
  const [title, setTitle] = useState(initialTitle);
  const [selected, setAssignee] = useState(initialAssignee);
  const assigneeBotId = bots.find((bot) => bot.id === selected)?.id ?? bots[0]?.id ?? "";
  const canSubmit = title.trim() && assigneeBotId && !pending;

  return (
    <AdaptiveOverlay
      title="New task"
      pending={pending}
      initialFocus={focusTitle ? titleRef : undefined}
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

          onSubmit({ title: title.trim(), assigneeBotId, status: "ready" });
        }}
      >
        <fieldset disabled={pending} className="min-w-0 space-y-3">
          <Field label="Task title">
            {({ id }) => (
              <Input
                ref={titleRef}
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
        </fieldset>
      </form>
      {error ? <Failure title="Could not create task" error={error} /> : null}
    </AdaptiveOverlay>
  );
}
