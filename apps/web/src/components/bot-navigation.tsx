import { AdaptiveOverlay } from "./dialog";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  getSessionOptions,
  getSessionQueryKey,
  listBotsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot } from "../api/generated/types.gen";
import { Maximize2, Minimize2 } from "lucide-react";
import { openSession } from "../lib/creation";
import { CreationActions, CreationFields, useCreationTarget } from "./creation-fields";
import { QuickAddTask } from "./quick-add-task";
import { Failure, Loading } from "./feedback";
import { useApp } from "../lib/app-state";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { errorText, refreshSessions } from "../lib/queries";
import { Button } from "./ui/button";

function useNewSession(open: (botId: string, id: number) => void) {
  const { notify } = useApp();
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (target: { botId: string; projectId: string }) => (await openSession(target)).data,
    onSuccess: (session, { botId }) => {
      // Seed the session detail so navigation opens immediately, then refresh in the background
      // to fill CLI details and update the session list without blocking the transition.
      queryClient.setQueryData(getSessionQueryKey({ path: { botId, sessionId: session.id } }), session);
      open(botId, session.id);
      void refreshSessions(botId);
    },
    onError: (cause) => notify(`Could not open a new session. ${errorText(cause)}`),
  });
}

export function ChatWidthButton({ className }: { className?: string }) {
  const wide = useChatWidth() === "wide";
  const label = wide ? "Use centered reading width" : "Use wide reading width";

  return (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-pressed={wide}
      aria-label={label}
      title={label}
      onClick={() => toggleChatWidth()}
      className={
        className ?? "hidden size-8 shrink-0 text-muted-foreground hover:text-foreground lg:inline-flex"
      }
    >
      {wide ? <Minimize2 className="size-4" aria-hidden /> : <Maximize2 className="size-4" aria-hidden />}
    </Button>
  );
}

type SessionProps = {
  botId: string;
  projectId?: string;
  onClose: () => void;
  open: (botId: string, id: number) => void;
};

export function NewSessionDialog({ sessionId, projectId, ...props }: SessionProps & { sessionId?: number }) {
  const source = useQuery({
    ...getSessionOptions({ path: { botId: props.botId, sessionId: sessionId ?? 0 } }),
    enabled: !!sessionId,
  });

  const bots = useQuery(listBotsOptions());
  const error = bots.error ?? (sessionId ? source.error : null);

  if (!bots.data || (sessionId && !source.data))
    return (
      <AdaptiveOverlay title="New session" onClose={props.onClose} footer={null}>
        {error ? <Failure title="Could not load session choices" error={error} /> : <Loading />}
      </AdaptiveOverlay>
    );

  return (
    <SessionCreation
      {...props}
      bots={bots.data.bots}
      projectId={sessionId ? source.data?.projectId : projectId}
    />
  );
}

export function SessionCreation({
  botId,
  projectId,
  bots,
  onClose,
  open,
  menu = false,
  allowTask = false,
}: SessionProps & { bots: Bot[]; menu?: boolean; allowTask?: boolean }) {
  const target = useCreationTarget(bots, botId, projectId);
  const [task, setTask] = useState(false);

  const create = useNewSession((bot, id) => {
    onClose();
    open(bot, id);
  });

  const { bot, project } = target;
  const disabled = !target.ready || create.isPending;

  if (task) {
    const taskForm = (
      <QuickAddTask
        projectId={project.projectId}
        bot={bot?.id}
        requireTarget
        bots={bots}
        selectionActive
        onCreated={onClose}
      />
    );

    if (menu) return taskForm;

    return (
      <AdaptiveOverlay
        title="New task"
        onClose={onClose}
        footer={
          <Button variant="secondary" onClick={() => setTask(false)}>
            Back
          </Button>
        }
      >
        {taskForm}
      </AdaptiveOverlay>
    );
  }

  const fields = (
    <div className="grid min-w-0 gap-3">
      <CreationFields kind="session" target={target} disabled={create.isPending} />
    </div>
  );

  const submit = (
    <Button
      aria-label={
        menu || allowTask
          ? "New session · " + (bot?.settingsReadOnly ? project.name : (bot?.name ?? "Choose Bot"))
          : undefined
      }
      disabled={disabled}
      onClick={() => bot?.id && !disabled && create.mutate({ botId: bot.id, projectId: project.projectId })}
    >
      New session
    </Button>
  );

  if (menu)
    return (
      <div className="grid min-w-0 gap-4 p-1">
        {fields}
        <CreationActions>
          <Button variant="secondary" disabled={disabled} onClick={() => setTask(true)}>
            New task
          </Button>
          {submit}
        </CreationActions>
        {create.error ? <Failure title="Could not create session" error={create.error} /> : null}
      </div>
    );

  return (
    <AdaptiveOverlay
      title="New session"
      onClose={onClose}
      pending={create.isPending}
      footer={
        <CreationActions>
          {allowTask ? (
            <Button variant="secondary" disabled={disabled} onClick={() => setTask(true)}>
              New task
            </Button>
          ) : (
            <Button variant="secondary" disabled={create.isPending} onClick={onClose}>
              Cancel
            </Button>
          )}
          {submit}
        </CreationActions>
      }
    >
      {fields}
      {create.error ? <Failure title="Could not create session" error={create.error} /> : null}
    </AdaptiveOverlay>
  );
}
