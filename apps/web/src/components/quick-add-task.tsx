import { fieldClass } from "./ui/input";
import { cn } from "../lib/utils";
import { CreationActions, CreationFields, useCreationTarget } from "./creation-fields";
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
import { Field, Input } from "./form";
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
  const [dialog, setDialog] = useState(false);
  const titleId = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const client = useQueryClient();

  const target = useCreationTarget(
    bots,
    bot ?? (requireTarget ? undefined : bots.find((b) => !b.settingsReadOnly)?.id),
    projectId,
  );

  const assigneeBotId = target.bot?.id;

  const create = useMutation({
    mutationFn: (body: TaskCreate) => createTask({ body, throwOnError: true }),
    onSuccess: async () => {
      setTitle("");
      target.project.reset();
      setDialog(false);
      await invalidateTasks(client);
      onCreated?.();
    },
  });

  const canSubmit = Boolean(target.ready && title.trim() && !create.isPending);

  const triggerButton = (
    <Button
      ref={trigger}
      type="button"
      size="icon-sm"
      variant="ghost"
      aria-label="New task"
      aria-haspopup="dialog"
      className={header ? "size-11" : "-ml-2 shrink-0 max-lg:size-11 pointer-coarse:size-11"}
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
    <div className={header ? "contents" : "space-y-2"}>
      {header ? (
        // Move only the button so resizing keeps both drafts and the open dialog mounted.
        triggerContainer ? (
          createPortal(triggerButton, triggerContainer)
        ) : null
      ) : (
        <form
          className={
            withDialog
              ? "flex flex-wrap items-center gap-2 rounded-dex-field border border-input bg-popover shadow-input px-3 py-1.5 transition-[color,box-shadow,background-color,border-color] hover:border-ring/50 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30"
              : "grid min-w-0 gap-3 p-1"
          }
          onSubmit={(event) => {
            event.preventDefault();

            if (canSubmit) {
              submit(taskBody(title, target));
            }
          }}
        >
          {withDialog ? (
            triggerButton
          ) : (
            <label className="text-xs font-medium" htmlFor={titleId}>
              Task title
            </label>
          )}
          <input
            id={titleId}
            type="text"
            aria-label="Task title"
            placeholder="New task…"
            value={title}
            maxLength={160}
            disabled={create.isPending}
            onChange={(event) => setTitle(event.target.value)}
            className={
              withDialog
                ? "h-8 dex-touch-row dex-touch:min-h-dex-target min-w-0 flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground"
                : cn(fieldClass, "h-9 max-lg:h-11 pointer-coarse:h-11")
            }
          />
          <CreationFields kind={withDialog ? "quick" : "task"} target={target} disabled={create.isPending} />
          {title.trim() ? (
            <Button
              type="submit"
              size={withDialog ? "xs" : "default"}
              className={withDialog ? undefined : "max-lg:h-11 pointer-coarse:h-11"}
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
          initialProject={target.project.projectId}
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
    create.mutate(body);
  }
}

function taskBody(title: string, target: ReturnType<typeof useCreationTarget>): TaskCreate {
  return {
    title: title.trim(),
    assigneeBotId: target.bot?.id ?? "",
    projectId: target.project.projectId,
    status: "ready",
  };
}

export function NewTaskDialog({
  bots,
  focusTitle,
  initialProject,
  initialTitle,
  initialAssignee,
  cancelLabel = "Cancel",
  pending,
  error,
  finalFocus,
  onClose,
  onCancel,
  onSubmit,
}: {
  bots: Bot[];
  focusTitle: boolean;
  initialProject: string;
  initialTitle: string;
  initialAssignee?: string;
  cancelLabel?: string;
  pending: boolean;
  error: unknown;
  finalFocus?: React.RefObject<HTMLButtonElement | null>;
  onClose: () => void;
  onCancel?: () => void;
  onSubmit: (body: TaskCreate) => void;
}) {
  const formId = useId();
  const titleRef = useRef<HTMLInputElement>(null);
  const target = useCreationTarget(bots, initialAssignee, initialProject);
  const [title, setTitle] = useState(initialTitle);
  const canSubmit = title.trim() && target.ready && !pending;

  return (
    <AdaptiveOverlay
      title="New task"
      pending={pending}
      initialFocus={focusTitle ? titleRef : undefined}
      finalFocus={finalFocus}
      onClose={onClose}
      footer={
        <CreationActions>
          <Button variant="secondary" disabled={pending} onClick={onCancel ?? onClose}>
            {cancelLabel}
          </Button>
          <Button type="submit" form={formId} disabled={!canSubmit}>
            Create task
          </Button>
        </CreationActions>
      }
    >
      <form
        id={formId}
        onSubmit={(event) => {
          event.preventDefault();

          if (!canSubmit) return;

          onSubmit(taskBody(title, target));
        }}
      >
        <fieldset disabled={pending} className="min-w-0 space-y-3">
          <Field label="Task title">
            {({ id }) => (
              <Input
                ref={titleRef}
                className="max-lg:h-11 pointer-coarse:h-11"
                id={id}
                value={title}
                onChange={(event) => setTitle(event.target.value)}
                maxLength={160}
              />
            )}
          </Field>
          <CreationFields kind="task" target={target} disabled={pending} />
        </fieldset>
      </form>
      {error ? <Failure title="Could not create task" error={error} /> : null}
    </AdaptiveOverlay>
  );
}
