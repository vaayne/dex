import { BotAvatar } from "../components/bot-avatar";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotSettings, useBotId } from "../lib/bot-scope";
import { useContext, useEffect, useEffectEvent, useLayoutEffect, useMemo, useState, useRef } from "react";
import { useIsMutating, useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { ArrowDown, Clock, GitBranch, Lock, Send } from "lucide-react";
import type { Attachment, UserItem, MessageInput, Session as SessionInfo } from "../api/generated/types.gen";
import {
  getSessionOptions,
  getSessionQueryKey,
  getHealthOptions,
  getMainSessionOptions,
  sendMessageMutation,
  abortSessionMutation,
  continueSessionMutation,
  compactSessionMutation,
  forkSessionMutation,
  withdrawMessageMutation,
  resolveAcpInteractionMutation,
  listModelsOptions,
  listSessionMonitorsOptions,
  listSessionsOptions,
  listBotsOptions,
  listBotRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { mergeHistory, retryMessage, retryRequest } from "../lib/session-state";
import { useMarkSeen } from "../lib/session-seen";
import { useSessionStream } from "../lib/session-stream";
import { errorText, refreshSessions, refreshBoardAttention } from "../lib/queries";
import { botModel, findModel } from "../lib/bot";
import { useApp } from "../lib/app-state";
import { useAttachments } from "../lib/attachments";
import { sessionKind, sessionTime } from "../lib/sessions";
import { SessionMonitors } from "../components/session-monitors";
import {
  ContextRing,
  resolveContextUsage,
  SessionAcpMode,
  SessionLocationDialog,
  SessionLocationTrigger,
  SessionModel,
  sessionSettingsSaveKey,
} from "../components/session-settings";
import { sessionRunnerSaveKey, useRunnerSendBlock } from "../components/session-runner";
import { sessionProjectSaveKey } from "../components/session-project";
import {
  sessionDraftEvent,
  putSessionDraft,
  takeSessionDraft,
  takeMainSessionDraft,
} from "../lib/session-draft";
import { ArtifactPreviewVisibility, playHaptic } from "../lib/native-host";
import { useChatWidth } from "../lib/chat-width";
import { Composer } from "../components/composer";
import { hasContext, useClearContext, LoadEarlierButton } from "../components/timeline-actions";
import { QuestionCard } from "../components/bot/question-card";
import { AcpInteractionCard } from "../components/bot/acp-interaction-card";
import { GenUIActionContext } from "../components/bot/genui-view";
import { ThreadContext } from "../components/bot/thread";
import { ThreadPanel } from "../components/bot/thread-panel";
import type { ThreadRef } from "../lib/threads";
import {
  RetryNotice,
  Transcript,
  type MessageActions,
  type QueuedActions,
} from "../components/bot/transcript";
import type { SlashCommand } from "../components/slash-commands";
import { ModelPicker } from "../components/model-picker";
import { Failure, Loading } from "../components/feedback";
import { MainPane, Note } from "../components/page";
import { Button, buttonVariants } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { cn, newId } from "../lib/utils";

export function SessionPage({ sessionId }: { sessionId?: number }) {
  const botId = useBotId();
  const settings = useBotSettings(botId);

  return settings.isPending ? (
    <MainPane>
      <Loading />
    </MainPane>
  ) : settings.isError ? (
    <MainPane>
      <div className="mx-auto max-w-[720px] px-4 py-10 sm:px-8">
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      </div>
    </MainPane>
  ) : sessionId ? (
    <Session key={sessionId} sessionId={sessionId} settings={settings.data} />
  ) : (
    <MainTimeline settings={settings.data} />
  );
}

export function MainTimeline({ settings, visible = true }: { settings: Settings; visible?: boolean }) {
  const botId = useBotId();
  const main = useQuery(getMainSessionOptions({ path: { botId } }));

  return main.isPending ? (
    <MainPane>
      <Loading label="Loading the main chat" />
    </MainPane>
  ) : main.isError ? (
    <MainPane>
      <Failure title="Could not open the timeline" error={main.error} retry={() => void main.refetch()} />
    </MainPane>
  ) : (
    <Session key={main.data.id} sessionId={main.data.id} settings={settings} main visible={visible} />
  );
}

// A child session links to the session that started it. The parent is Main or a session.
// A parent can belong to another bot, which then names it.
function ParentLink({
  parentId,
  parentBotId,
  parentBotName,
}: {
  parentId: number;
  parentBotId?: string;
  parentBotName?: string;
}) {
  const own = useBotId();
  const botId = parentBotId ?? own;
  const parent = useQuery(getSessionOptions({ path: { botId, sessionId: parentId } }));
  const title = parent.data ? (parent.data.main ? "Main" : parent.data.title || "a session") : "…";
  const name = parentBotName ? `${title} in ${parentBotName}` : title;

  const className = cn(
    buttonVariants({ variant: "ghost", size: "sm" }),
    "max-w-40 gap-1 px-1.5 text-muted-foreground",
  );

  const label = `Started by ${name}`;

  const content = (
    <>
      <GitBranch aria-hidden="true" />
      <span className="hidden truncate sm:inline">
        {parentBotName ? `${parentBotName} · ${title}` : title}
      </span>
    </>
  );

  return parent.data?.main ? (
    <Link to="/b/$botId" params={{ botId }} className={className} title={label} aria-label={label}>
      {content}
    </Link>
  ) : (
    <Link
      to="/b/$botId/s/$sessionId"
      params={{ botId, sessionId: String(parentId) }}
      className={className}
      title={label}
      aria-label={label}
    >
      {content}
    </Link>
  );
}

/**
 * The session title and a compact link to its source session. The full source stays in the label
 * and tooltip so that it does not take space from the title.
 */
export function SessionTitle({
  session,
  heading,
  mainTitle,
}: {
  session: SessionInfo;
  heading: boolean;
  mainTitle: string;
}) {
  const switchable = ["Main", "Session"].includes(sessionKind(session));

  return (
    <>
      <h1
        id={heading ? "page-title" : undefined}
        tabIndex={-1}
        className="min-w-0 truncate text-sm font-medium outline-none"
      >
        {session.main ? mainTitle : session.title || "New session"}
      </h1>
      {switchable ? null : <OriginPill session={session} />}
      {!session.main && switchable && session.parentId !== undefined ? (
        <ParentLink
          parentId={session.parentId}
          parentBotId={session.parentBotId}
          parentBotName={session.parentBotName}
        />
      ) : null}
    </>
  );
}

function ForkOrigin({ origin }: { origin: NonNullable<SessionInfo["forkedFrom"]> }) {
  const botId = useBotId();
  const name = origin.main ? "Main" : origin.title || "a session";

  return (
    <div className="flex items-start gap-2.5 rounded-md bg-muted px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground shadow-card">
      <GitBranch className="mt-0.5 size-3.5 shrink-0" aria-hidden />
      <p>
        Forked from{" "}
        {origin.main ? (
          <Link to="/b/$botId" params={{ botId }} className="font-medium text-foreground underline">
            {name}
          </Link>
        ) : (
          <Link
            to="/b/$botId/s/$sessionId"
            params={{ botId, sessionId: String(origin.id) }}
            className="font-medium text-foreground underline"
          >
            {name}
          </Link>
        )}
        . The original session is unchanged. Files on disk are not rolled back.
      </p>
    </div>
  );
}

function OriginPill({ session }: { session: SessionInfo }) {
  const botId = useBotId();

  if (!["web", "automation"].includes(session.channel))
    return (
      <Badge variant="secondary" className="h-5 shrink-0 gap-1 px-2 text-xs">
        <Send className="size-[11px]" /> {session.channel} · read-only
      </Badge>
    );

  if (session.channel === "automation") {
    const pill = (
      <Badge variant="secondary" className="h-5 shrink-0 gap-1 px-2 text-xs">
        <Clock className="size-[11px]" /> Automation
      </Badge>
    );

    return session.automationId ? (
      <Link
        to="/b/$botId/automations/$automationId"
        params={{ botId, automationId: session.automationId }}
        className="shrink-0 rounded-full hover:opacity-80"
      >
        {pill}
      </Link>
    ) : (
      pill
    );
  }

  return null;
}

function Session({
  sessionId,
  settings,
  main = false,
  visible = true,
}: {
  sessionId: number;
  settings: Settings;
  main?: boolean;
  visible?: boolean;
}) {
  const botId = useBotId();
  const previewVisible = useContext(ArtifactPreviewVisibility) && visible;
  const chatWidth = useChatWidth();

  const { session, state, setState, queued, setQueued, connection, streamError, reconnect } =
    useSessionStream(sessionId, main);

  useMarkSeen(botId, sessionId);

  const readOnly = session.data?.readOnly ?? true;

  const refetchSession = session.refetch;

  // The live stream carries native events only. The question changes in the control store when its answer
  // ends, so the page polls while an answer waits.
  const answerWaiting = session.data?.question?.status === "answered";

  useEffect(() => {
    if (!answerWaiting || !visible) return;

    const timer = setInterval(() => void refetchSession({ cancelRefetch: false }), 2000);

    return () => clearInterval(timer);
  }, [answerWaiting, refetchSession, visible]);

  const sessions = useQuery({
    ...listSessionsOptions({ path: { botId } }),
    enabled: !readOnly,
  });

  // Main stops only the run that it shows. Stop never reaches child sessions.
  const isMain = main || session.data?.main === true;

  const health = useQuery(getHealthOptions());
  const memory = health.data ? `${health.data.dataDir}/memory` : undefined;
  const app = useApp();
  const [localDraft, setLocalDraft] = useState("");
  const draft = main ? app.composer.text : localDraft;
  const setDraft = main ? app.setComposerText : setLocalDraft;

  const [jump, setJump] = useState(false);
  const [thread, setThread] = useState<{ ref: ThreadRef; opener: HTMLButtonElement } | null>(null);

  const threads = useMemo(
    () => ({
      open: (ref: ThreadRef, opener: HTMLButtonElement) => setThread({ ref, opener }),
      children: state.children,
      connection,
    }),
    [state.children, connection],
  );

  const [announcement, setAnnouncement] = useState("");
  const clear = useClearContext(sessionId, state.running, () => setAnnouncement("Context cleared."));
  const wasRunning = useRef(false);
  const scroller = useRef<HTMLDivElement>(null);
  const pinned = useRef(true);
  const lastScrollTop = useRef(0);
  const failedMessage = useRef<{ body: MessageInput; attachments: Attachment[] } | null>(null);
  const queryClient = useQueryClient();
  const send = useMutation(sendMessageMutation());
  const models = useQuery(listModelsOptions());
  const files = useAttachments(main);

  const applyDraft = useEffectEvent((text: string, sharedFiles: File[]) => {
    if (text) setDraft((prior) => (prior ? `${prior}\n\n${text}` : text));

    if (sharedFiles.length) files.add(sharedFiles);
  });

  useEffect(() => {
    function receive() {
      const shared = main && !readOnly ? takeMainSessionDraft(botId) : undefined;
      const text = [takeSessionDraft(botId, sessionId), shared?.text].filter(Boolean).join("\n\n");

      applyDraft(text, shared?.files ?? []);
    }

    receive();
    window.addEventListener(sessionDraftEvent, receive);

    return () => window.removeEventListener(sessionDraftEvent, receive);
  }, [botId, sessionId, main, readOnly]);

  // A session with its own model sends with that model, not the bot's.
  const own = session.data?.settings;

  const model = own?.modelId
    ? findModel(own.provider ?? "", own.modelId, models.data?.models)
    : botModel(settings.bot, models.data?.models);

  const fallback = findModel(
    settings.bot.fallbackProvider,
    settings.bot.fallbackModelId,
    models.data?.models,
  );

  const effectiveModelProvider = own?.modelId ? own.provider : settings.bot.provider;
  const acpProvider = settings.providers.find((p) => p.id === effectiveModelProvider && p.api === "acp");
  const isAcp = Boolean(acpProvider);

  const effectiveRunner = session.data?.runnerId || settings.bot.runnerId || "local";
  const modelReady = model.ok || (!isAcp && fallback.ok);

  // Withdrawing an answer opens its question again.
  const withdraw = useMutation({ ...withdrawMessageMutation(), onSuccess: () => void refetchSession() });

  const resolveInteraction = useMutation({
    ...resolveAcpInteractionMutation(),
    onSuccess: () => void refetchSession(),
  });

  // The native queue is the source of the list: only messages that the stream shows as queued can be withdrawn.
  const queuedActions: QueuedActions = {
    ids: new Set(state.items.flatMap((item) => (item.kind === "user" && item.queued ? [item.id] : []))),
    pending: withdraw.isPending,
    // Edit does not keep the queue position. The text returns to the box and sends again as a new message.
    edit: (id) =>
      withdraw.mutate(
        { path: { botId, sessionId, messageId: id } },
        {
          onSuccess: (message) => {
            setDraft((prior) => (prior.trim() ? `${message.text}\n\n${prior}` : message.text));
            files.restore(message.attachments);
          },
        },
      ),
    remove: (id) => withdraw.mutate({ path: { botId, sessionId, messageId: id } }),
  };

  const abort = useMutation({
    ...abortSessionMutation(),
    onMutate: () => playHaptic("warning"),
    onSuccess: async () => {
      if (!isMain) setQueued([]);
      await Promise.all([refreshSessions(botId), refetchSession()]);
    },
  });

  // Announce the start and the end of a run once each, not each streamed token.
  useEffect(() => {
    if (state.running && !wasRunning.current) setAnnouncement("The bot is working.");

    if (!state.running && wasRunning.current) {
      setAnnouncement("The bot finished.");
      // A finished run may have asked a question, consumed an answer, or created a monitor.
      void refetchSession();
      void queryClient.invalidateQueries({
        queryKey: listSessionMonitorsOptions({ path: { botId, sessionId } }).queryKey,
      });
    }

    wasRunning.current = state.running;
  }, [state.running, refetchSession, queryClient, botId, sessionId]);

  const items = [
    ...state.items,
    ...queued.filter((item) => !state.items.some((remote) => remote.id === item.id)),
  ];

  const chatPane = useRef<HTMLDivElement>(null);
  const locationTriggerRef = useRef<HTMLButtonElement>(null);
  const [locationOpen, setLocationOpen] = useState(false);
  const [revealedPendingKey, setRevealedPendingKey] = useState<string | null>(null);
  // Leave the classic scrollbar space outside both the composer and the Jump control.
  const [gutter, setGutter] = useState(0);

  useLayoutEffect(() => {
    const pane = chatPane.current;
    const container = scroller.current;
    const transcript = container?.firstElementChild;

    if (!pane || !container || !transcript) return;

    const measure = () => {
      if (pinned.current) {
        container.scrollTop = container.scrollHeight;
        lastScrollTop.current = container.scrollTop;
      }

      setGutter(container.offsetWidth - container.clientWidth);
    };

    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(pane);
    observer.observe(transcript);
    observer.observe(container);

    return () => observer.disconnect();
  }, []);

  const blank =
    !items.length &&
    !state.notifications?.entries.length &&
    state.historyBefore === undefined &&
    connection === "ready";

  const bots = useQuery(listBotsOptions());

  const channelsRunning = bots.data?.bots.find((item) => item.id === botId)?.activity?.runningChannels ?? 0;

  const recent = (sessions.data?.sessions ?? [])
    .filter((item) => !item.main && item.id !== sessionId && item.botId === undefined)
    .sort((a, b) => b.updatedAt - a.updatedAt)
    .slice(0, 3);

  const runnerBlock = useRunnerSendBlock(session.data);
  const savingModelOrMode = useIsMutating({ mutationKey: sessionSettingsSaveKey(sessionId) }) > 0;
  const savingProject = useIsMutating({ mutationKey: sessionProjectSaveKey(sessionId) }) > 0;
  const savingSettings = savingModelOrMode || savingProject;
  const savingRunner = useIsMutating({ mutationKey: sessionRunnerSaveKey(sessionId) }) > 0;
  const locationPending = savingRunner || savingProject;
  const settingsPending = locationPending || savingModelOrMode;

  const reason = !modelReady
    ? "Choose an available model before you send."
    : connection !== "ready"
      ? "dex is reconnecting to the bot…"
      : savingSettings
        ? "Saving the Session settings…"
        : runnerBlock;

  const continueRun = useMutation({
    ...continueSessionMutation(),
    onSuccess: () => void refreshSessions(botId),
  });

  const compact = useMutation(compactSessionMutation());
  const failedCompact = useRef<{ sessionId: number; instructions: string; id: string } | null>(null);
  const pending = send.isPending || abort.isPending || continueRun.isPending || compact.isPending;
  const navigate = useNavigate();
  const fork = useMutation(forkSessionMutation());

  const failedFork = useRef<{
    sessionId: number;
    entryId: number;
    before: boolean;
    runnerId?: string;
    id: string;
  } | null>(null);

  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));
  const runnerList = runners.data?.runners ?? [];

  const runnerNames = useMemo(
    () => new Map((runners.data?.runners ?? []).map((env) => [env.id, env.name])),
    [runners.data?.runners],
  );

  const runsIn = session.data?.runnerId || runnerList.find((env) => env.default)?.id;
  const cliRunner = acpProvider?.runnerId || "local";

  const runnerName = (id: string) =>
    runnerList.find((env) => env.id === id)?.name ?? (id === "local" ? "Local" : id);

  // A fork opens as its own Session. Edit in new session carries the message text, not its attachments.
  const messageActions: MessageActions = {
    pending: fork.isPending,
    forkTargets: runnerList.filter((env) => env.id !== runsIn),
    fork: (entryId, before, text, runnerId) => {
      const prior = failedFork.current;

      const id =
        prior?.sessionId === sessionId &&
        prior.entryId === entryId &&
        prior.before === before &&
        prior.runnerId === runnerId
          ? prior.id
          : newId();

      const body = { id, entryId, before, runnerId };
      failedFork.current = { ...body, sessionId };

      fork.mutate(
        { path: { botId, sessionId }, body },
        {
          onSuccess: async (created) => {
            failedFork.current = null;

            if (text) putSessionDraft(botId, created.sessionId, text);

            await refreshSessions(botId);
            await navigate({
              to: "/b/$botId/s/$sessionId",
              params: { botId, sessionId: String(created.sessionId) },
            });
          },
        },
      );
    },
  };

  const error = send.error ?? abort.error ?? continueRun.error ?? compact.error ?? fork.error;
  const empty = !hasContext(items);

  const compactCommand: SlashCommand = {
    name: "compact",
    args: "[what to keep]",
    help: "Summarize older messages to free context. Text after the command says what to keep.",
    // The composer is disabled without an available model, so that case never reaches here.
    unavailable: empty ? "There is nothing to compact yet." : undefined,
    run: async (instructions) => {
      const prior = failedCompact.current;

      const id = prior?.sessionId === sessionId && prior.instructions === instructions ? prior.id : newId();
      failedCompact.current = { sessionId, instructions, id };

      await compact.mutateAsync({
        path: { botId, sessionId },
        body: { id, instructions },
      });
      failedCompact.current = null;

      return true;
    },
  };

  const cliCommands = acpProvider?.acpCommands;
  const cliCompact = cliCommands?.some(({ name }) => name.toLowerCase() === "compact");

  const commands: SlashCommand[] = [
    {
      name: "clear",
      aliases: ["new"],
      args: "[handoff]",
      help: "Start a new context. Text after the command is carried into it.",
      unavailable: empty ? "The context is already empty." : undefined,
      run: (handoff) => clear.submit(handoff),
    },
    ...(cliCompact
      ? []
      : [
          isAcp
            ? { ...compactCommand, unavailable: "Use /clear or switch to an API model." }
            : compactCommand,
        ]),
  ];

  const contextUsage = resolveContextUsage(
    isAcp,
    items,
    session.data?.acpUsage,
    settings.bot.contextWindow ?? settings.contextWindow,
  );

  async function sendText(
    text: string,
    attachments: Attachment[],
    answersQuestionId?: string,
    mode: MessageInput["mode"] = "followUp",
  ) {
    abort.reset();
    continueRun.reset();
    compact.reset();
    fork.reset();
    const ids = attachments.map((a) => a.id);

    const body = retryRequest(failedMessage.current?.body, {
      id: newId(),
      text,
      attachments: ids,
      answersQuestionId,
      mode,
    });

    failedMessage.current = { body, attachments };

    const local: UserItem = {
      kind: "user",
      id: body.id,
      text,
      attachments,
      queued: true,
      steer: body.mode === "steer",
    };

    setQueued((previous) => [...previous, local]);

    try {
      if (!answersQuestionId) playHaptic("light");
      await send.mutateAsync({ path: { botId, sessionId }, body });

      if (answersQuestionId) {
        playHaptic("success");
        // Control saved the answer, so the card goes away now. It does not wait for the answer to run.
        // A later refetch shows the question again if control reopens it, for example after a withdrawal.
        queryClient.setQueryData<SessionInfo>(getSessionQueryKey({ path: { botId, sessionId } }), (current) =>
          current?.question?.id === answersQuestionId
            ? { ...current, question: { ...current.question, status: "answered", answer: text } }
            : current,
        );
      }

      failedMessage.current = null;
      setDraft((current) => (current.trim() === text ? "" : current));
      files.sent(ids);
      await refreshSessions(botId);

      // A plain message leaves the question as it was.
      if (answersQuestionId) await Promise.all([refetchSession(), refreshBoardAttention()]);
    } catch (cause) {
      setQueued((previous) => previous.filter((item) => item.id !== body.id));

      // A refused answer means the question closed meanwhile.
      if (answersQuestionId) void refetchSession();

      throw cause;
    }
  }

  function retryText(index: number) {
    if (isAcp) return;

    const item = items[index];

    // The run already holds the message, so native continue answers it without a second copy.
    if (item?.kind === "error" && item.failure) {
      abort.reset();
      continueRun.mutate({ path: { botId, sessionId }, body: { id: newId() } });

      return;
    }

    const previous = retryMessage(state.items, index);

    if (previous?.kind === "user") {
      failedMessage.current = null;
      void sendText(previous.text, previous.attachments ?? []).catch(() => {});
    }
  }

  const running = state.running;
  const interaction = running ? session.data?.acpInteraction : undefined;
  const openQuestion = session.data?.question?.status === "open" ? session.data.question : undefined;
  const pendingKey = interaction ? `acp:${interaction.id}` : openQuestion ? `q:${openQuestion.id}` : null;
  const nextRevealedKey = revealedPendingKey === pendingKey ? revealedPendingKey : null;

  if (nextRevealedKey !== revealedPendingKey) setRevealedPendingKey(nextRevealedKey);

  const composerRevealed = Boolean(pendingKey && nextRevealedKey === pendingKey);
  const hideComposer = Boolean(pendingKey) && !composerRevealed;

  if ((!visible || (hideComposer && !locationPending)) && locationOpen) setLocationOpen(false);

  const resolving = resolveInteraction.variables?.body.interactionId === interaction?.id;

  const stoppable = isMain
    ? connection === "ready" && running && Boolean(state.runTarget)
    : running || items.some((item) => item.kind === "user" && item.queued) || session.data?.busy === true;

  function handleStop() {
    if (!sessionId) return;

    if (isMain) {
      if (connection !== "ready" || !running || !state.runTarget) return;

      abort.mutate({ path: { botId, sessionId }, query: { runTarget: state.runTarget } });
    } else {
      abort.mutate({ path: { botId, sessionId } });
    }
  }

  function toggleComposer() {
    if (!pendingKey) return;
    setRevealedPendingKey((current) => (current === pendingKey ? null : pendingKey));
  }

  const composer = readOnly ? null : (
    <>
      <div className="mb-2 flex flex-col gap-2 empty:hidden">
        {withdraw.error ? (
          <div role="alert">
            <Note tone="warn">
              {/already started/.test(errorText(withdraw.error))
                ? "It already started, so it can no longer be changed."
                : "Could not withdraw the message."}
            </Note>
          </div>
        ) : null}
        {abort.isSuccess ? (
          <div role="status">
            <Note>
              Stop requested. Earlier actions are not undone. Processes and remote work may continue.
            </Note>
          </div>
        ) : null}
        {error ? (
          <Failure
            title="Could not complete this action"
            error={error}
            retry={() => {
              const failed = failedMessage.current;

              if (send.isError && failed)
                void sendText(
                  failed.body.text,
                  failed.attachments,
                  failed.body.answersQuestionId,
                  failed.body.mode,
                ).catch(() => {});
              else if (abort.isError && abort.variables) abort.mutate(abort.variables);
            }}
          />
        ) : null}
        {clear.refused ? (
          <div role="alert">
            <Note tone="warn">
              <strong className="font-medium">Context not cleared.</strong> {settings.bot.name} is working.
              Wait for the reply or stop it, then try again.
            </Note>
          </div>
        ) : null}
        {clear.error ? <Failure title="Could not clear context" error={clear.error} /> : null}
        {isAcp && cliRunner !== effectiveRunner ? (
          <p className="px-2 text-xs text-muted-foreground">
            This model runs on {runnerName(cliRunner)}, and this Session works on{" "}
            {runnerName(effectiveRunner)}. Select a model on {runnerName(effectiveRunner)}.
          </p>
        ) : null}
        {isAcp && session.data?.acpHandoff ? (
          <p className="px-2 text-xs text-muted-foreground">
            The next message starts a new CLI session with this conversation as context.
          </p>
        ) : null}
        {session.data ? (
          <SessionMonitors
            sessionId={session.data.id}
            writable={!session.data.readOnly}
            visible={visible}
            ready={connection === "ready"}
          />
        ) : null}
        {interaction ? (
          <AcpInteractionCard
            key={interaction.id}
            interaction={interaction}
            botName={settings.bot.name}
            pending={resolving && resolveInteraction.isPending}
            autoFocus={visible}
            stoppable={stoppable}
            stopPending={pending}
            composerRevealed={composerRevealed}
            error={resolving && resolveInteraction.error ? errorText(resolveInteraction.error) : undefined}
            respond={(answer) =>
              resolveInteraction.mutate({
                path: { botId, sessionId },
                body: { interactionId: interaction.id, ...answer },
              })
            }
            onStop={handleStop}
            onToggleComposer={toggleComposer}
          />
        ) : null}
        {openQuestion ? (
          <QuestionCard
            key={openQuestion.id}
            question={openQuestion}
            botName={settings.bot.name}
            pending={send.isPending}
            autoFocus={visible}
            stoppable={stoppable}
            stopPending={pending}
            composerRevealed={composerRevealed}
            answer={(text) => void sendText(text, [], openQuestion.id).catch(() => {})}
            onStop={handleStop}
            onToggleComposer={toggleComposer}
          />
        ) : null}
      </div>
      {hideComposer ? null : (
        <Composer
          controls={
            session.data ? (
              <div className="flex min-w-0 items-center gap-1">
                <SessionModel session={session.data} settings={settings} />
              </div>
            ) : null
          }
          footer={
            session.data ? (
              <div className="mt-1.5 flex min-h-6 items-center justify-between gap-2 px-1">
                <div className="flex min-w-0 flex-1 items-center overflow-hidden">
                  <SessionLocationTrigger
                    triggerRef={locationTriggerRef}
                    session={session.data}
                    runnerName={runnerName(effectiveRunner)}
                    quiet={effectiveRunner === "local" && !session.data.cwd && !isAcp}
                    open={locationOpen}
                    onOpen={() => setLocationOpen(true)}
                  />
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <SessionAcpMode session={session.data} settings={settings} pending={settingsPending} />
                  {contextUsage ? (
                    <ContextRing
                      usage={contextUsage}
                      onCompact={
                        !isAcp && !empty && !running && !pending
                          ? () => void compactCommand.run("").catch(() => {})
                          : undefined
                      }
                    />
                  ) : null}
                </div>
              </div>
            ) : null
          }
          commands={commands}
          cliCommands={cliCommands}
          fix={
            modelReady ? (
              runnerBlock && !settingsPending ? (
                <button
                  type="button"
                  className="font-medium text-primary underline pointer-coarse:min-h-11"
                  onClick={() => setLocationOpen(true)}
                >
                  Open Runner settings
                </button>
              ) : null
            ) : settings.providers.length ? (
              <ModelPicker
                trigger={
                  <button
                    type="button"
                    className="font-medium text-primary underline pointer-coarse:min-h-11"
                  >
                    Choose a model
                  </button>
                }
              />
            ) : (
              <Link
                className="inline-flex items-center font-medium text-primary underline pointer-coarse:min-h-11"
                to="/settings/providers"
              >
                Add a provider
              </Link>
            )
          }
          files={files}
          running={running}
          queueOnly={isAcp && !acpProvider?.acpCanSteer}
          stoppable={stoppable}
          pending={pending}
          disabledReason={reason}
          placeholder={`Message ${settings.bot.name}`}
          autoFocus
          onSend={(text, mode) => sendText(text, files.ready, undefined, mode)}
          onStop={handleStop}
          text={draft}
          onTextChange={setDraft}
        />
      )}
      {visible && locationOpen && (!hideComposer || locationPending) && session.data ? (
        <SessionLocationDialog
          session={session.data}
          settings={settings}
          pending={locationPending}
          triggerRef={locationTriggerRef}
          onClose={() => setLocationOpen(false)}
        />
      ) : null}
    </>
  );

  const sendReplyRef = useRef(sendText);

  useEffect(() => {
    sendReplyRef.current = sendText;
  });

  const canReplyGenUI = !readOnly && !reason;

  const genUIActions = useMemo(
    () => ({
      interactive: canReplyGenUI,
      onReply: (text: string) => sendReplyRef.current(text, []),
    }),
    [canReplyGenUI],
  );

  const transcript =
    sessionId && session.isPending ? (
      <div className="flex h-60 items-center justify-center">
        <Loading />
      </div>
    ) : sessionId && session.isError ? (
      <div className="flex flex-col items-start gap-4">
        <Failure
          title="Could not load this session"
          error={session.error}
          retry={() => void session.refetch()}
        />
        <Link className="text-sm font-medium text-primary underline" to="/b/$botId" params={{ botId }}>
          Open timeline
        </Link>
      </div>
    ) : (
      <>
        {readOnly ? (
          <div className="flex items-start gap-2.5 rounded-md bg-muted px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground shadow-card">
            <Lock className="mt-0.5 size-3.5 shrink-0" />
            <p>{readOnlyCopy(session.data?.channel)}</p>
          </div>
        ) : null}
        {connection === "connecting" ? (
          <p role="status" className="px-1 text-sm text-muted-foreground">
            Connecting to the chat…
          </p>
        ) : connection === "error" ? (
          <div role="alert" className="flex flex-col gap-2 rounded-md bg-orange-tint px-3.5 py-3 text-xs">
            <div className="flex items-center gap-2 font-medium text-foreground">
              <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-orange" />
              Connection lost.
            </div>
            <p className="pl-3.5 text-muted-foreground [overflow-wrap:anywhere]">
              {streamError || "Messages are paused until the stream returns. Your transcript stays here."}
            </p>
            <div className="pl-3.5">
              <Button size="xs" variant="secondary" onClick={() => reconnect.current?.()}>
                Reconnect
              </Button>
            </div>
          </div>
        ) : null}
        {session.data?.forkedFrom ? <ForkOrigin origin={session.data.forkedFrom} /> : null}
        <LoadEarlierButton
          sessionId={sessionId}
          before={state.historyBefore}
          beforeNotification={state.notifications?.before}
          onPage={(page, beforeNotification) =>
            setState((previous) => mergeHistory(previous, page, beforeNotification))
          }
        />
        <ArtifactPreviewVisibility.Provider value={previewVisible}>
          <GenUIActionContext.Provider value={genUIActions}>
            <Transcript
              sessionId={sessionId}
              items={items}
              notifications={state.notifications?.entries}
              running={running}
              retry={retryText}
              canRetry={!isAcp && !readOnly && !reason && !pending}
              memory={memory}
              runners={runnerNames}
              queuedActions={readOnly ? undefined : queuedActions}
              messageActions={readOnly ? undefined : messageActions}
            />
          </GenUIActionContext.Provider>
        </ArtifactPreviewVisibility.Provider>
        {state.retry && !isAcp ? <RetryNotice retry={state.retry} /> : null}
        {running &&
        !state.retry &&
        !items.some((item) => item.kind === "tool" && item.status === "running") &&
        items.at(-1)?.kind !== "assistant" &&
        items.at(-1)?.kind !== "thinking" ? (
          <div className="flex min-h-6 items-center gap-2 text-sm text-muted-foreground">
            <BotAvatar bot={settings.bot} className="animate-[bob_1.2s_ease-in-out_infinite]" />
            {`${settings.bot.name} is working…`}
          </div>
        ) : null}
        {blank && readOnly ? (
          <p className="my-auto py-12 text-center text-sm text-muted-foreground">{`No messages yet.`}</p>
        ) : null}
      </>
    );

  const status = (
    <div className="sr-only" role="status" aria-live="polite">
      {announcement}
    </div>
  );

  return (
    <section
      data-chat-width={chatWidth}
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background"
    >
      <ThreadContext.Provider value={threads}>
        <div className="relative flex min-h-0 flex-1">
          <div ref={chatPane} className="flex min-w-0 flex-1 flex-col">
            <div className={cn("relative flex min-h-0 flex-1", blank && "hidden")}>
              <div
                ref={scroller}
                data-transcript-scroll
                className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-3 sm:px-8"
                onScroll={() => {
                  const el = scroller.current;

                  if (!el) return;

                  const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
                  const scrolledUp = el.scrollTop < lastScrollTop.current;
                  lastScrollTop.current = el.scrollTop;

                  // Only an upward scroll unpins; layout or content growth keeps the view pinned.
                  if (distance < 100) pinned.current = true;
                  else if (scrolledUp) pinned.current = false;

                  setJump(!pinned.current);
                }}
              >
                {/* The padding sits outside the width cap, as for the composer, so both share one column. */}
                <div
                  className={cn(
                    "mx-auto flex min-h-full w-full flex-col justify-end gap-3 py-8",
                    chatWidth === "wide" ? "max-w-[1280px]" : "max-w-[760px]",
                  )}
                >
                  {transcript}
                </div>
              </div>
              {jump ? (
                <div
                  className="pointer-events-none absolute inset-x-0 bottom-3 flex justify-center"
                  style={gutter ? { marginRight: gutter } : undefined}
                >
                  <Button
                    size="icon-lg"
                    variant="secondary"
                    aria-label="Jump to latest"
                    title="Jump to latest"
                    className="pointer-events-auto size-11 rounded-full shadow-card"
                    onClick={() => {
                      pinned.current = true;
                      setJump(false);
                      scroller.current?.scrollTo({
                        top: scroller.current.scrollHeight,
                        behavior: "instant",
                      });

                      if (scroller.current) lastScrollTop.current = scroller.current.scrollTop;
                    }}
                  >
                    <ArrowDown aria-hidden className="size-4" />
                  </Button>
                </div>
              ) : null}
            </div>
            {readOnly ? (
              session.data ? (
                <div
                  className={cn(
                    "mx-auto w-full shrink-0 px-3 pb-3 empty:hidden sm:px-8 sm:pb-5",
                    chatWidth === "wide" ? "max-w-[calc(1280px+4rem)]" : "max-w-[calc(760px+4rem)]",
                  )}
                  style={gutter ? { marginRight: gutter } : undefined}
                >
                  <SessionMonitors
                    sessionId={session.data.id}
                    writable={false}
                    visible={visible}
                    ready={connection === "ready"}
                  />
                </div>
              ) : null
            ) : (
              <div
                className={cn(
                  "shrink-0 px-3 pb-3 sm:px-8 sm:pb-5",
                  blank && "flex min-h-0 flex-1 items-center",
                )}
                style={gutter ? { marginRight: gutter } : undefined}
              >
                <div
                  className={cn(
                    "relative mx-auto w-full",
                    chatWidth === "wide" ? "max-w-[1280px]" : "max-w-[760px]",
                  )}
                >
                  {blank ? (
                    <div className="mb-4 px-2">
                      <BotAvatar bot={settings.bot} className="mb-3 size-12 rounded-2xl text-xl" />
                      <p className="text-xl leading-tight font-semibold tracking-[-0.01em] text-foreground">
                        {`What should ${settings.bot.name} do?`}
                      </p>
                      {!session.data?.main && (
                        <p className="mt-1.5 text-sm leading-relaxed text-muted-foreground">
                          This session has its own context. It does not see the main timeline.
                        </p>
                      )}
                    </div>
                  ) : null}
                  {composer}
                  {blank ? (
                    <div className="mt-6">
                      <p className="mb-1 px-2 text-xs font-medium text-muted-foreground">This bot so far</p>
                      <ul className="text-sm">
                        <li className="flex items-baseline gap-3 border-t border-border px-2 py-2 first:border-t-0">
                          <span className="min-w-0 flex-1 text-muted-foreground">Model</span>
                          <span className={model.ok ? "text-foreground" : "text-muted-foreground"}>
                            {model.ok ? model.label : "None chosen"}
                          </span>
                        </li>
                        <li className="flex items-baseline gap-3 border-t border-border px-2 py-2">
                          <span className="min-w-0 flex-1 text-muted-foreground">Channels</span>
                          <span className="text-foreground">
                            {channelsRunning ? `${channelsRunning} connected` : "None connected"}
                          </span>
                        </li>
                        <li className="flex items-baseline gap-3 border-t border-border px-2 py-2">
                          <span className="min-w-0 flex-1 text-muted-foreground">Sessions</span>
                          <span className="text-foreground tabular-nums">
                            {sessions.data?.sessions.length ?? 0}
                          </span>
                        </li>
                      </ul>
                    </div>
                  ) : null}
                  {blank && recent.length ? (
                    <div className="mt-6">
                      <p className="mb-1 px-2 text-xs font-medium text-muted-foreground">
                        Recent in this bot
                      </p>
                      <ul>
                        {recent.map((item) => (
                          <li key={item.id}>
                            <Link
                              to="/b/$botId/s/$sessionId"
                              params={{ botId, sessionId: String(item.id) }}
                              className="flex items-baseline gap-3 rounded-md px-2 py-2 hover:bg-accent"
                            >
                              <span className="min-w-0 flex-1 truncate text-sm text-foreground">
                                {item.title || "New session"}
                              </span>
                              <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                                {sessionTime(item.updatedAt)}
                              </span>
                            </Link>
                          </li>
                        ))}
                      </ul>
                    </div>
                  ) : null}
                </div>
              </div>
            )}
          </div>
          {/* A hidden Main must also unmount the thread and its narrow-screen portal. */}
          {visible && thread ? (
            <ThreadPanel thread={thread.ref} opener={thread.opener} onClose={() => setThread(null)} />
          ) : null}
        </div>
      </ThreadContext.Provider>
      {status}
    </section>
  );
}

function readOnlyCopy(channel?: SessionInfo["channel"]) {
  const names = { telegram: "Telegram", wechat: "WeChat", feishu: "Feishu" };

  if (channel === "telegram" || channel === "wechat" || channel === "feishu")
    return `You can read this conversation here. Reply in ${names[channel]}.`;

  return channel === "automation" ? "You can read this run here." : "You can read this conversation here.";
}
