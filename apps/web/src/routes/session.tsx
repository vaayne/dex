import { projectBot } from "../lib/bot-scope";
import { projectResources, settingsReturnState, useProjectRoutes } from "../lib/project-navigation";
import { useCurrentCLI } from "../components/provider-quota";
import { SessionStatusIcon } from "../components/session-status";
import { BotAvatar } from "../components/bot-avatar";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotSettings, useBotId } from "../lib/bot-scope";
import {
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useMemo,
  useState,
  useRef,
} from "react";
import { useIsMutating, useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useLocation, useNavigate } from "@tanstack/react-router";
import { ArrowDown, Check, GitBranch } from "lucide-react";
import type {
  Attachment,
  BoundaryItem,
  UserItem,
  MessageInput,
  Session as SessionInfo,
} from "../api/generated/types.gen";
import {
  getSessionQueryKey,
  getHealthOptions,
  getMainSessionOptions,
  sendMessageMutation,
  abortSessionMutation,
  continueSessionMutation,
  compactSessionMutation,
  forkSessionMutation,
  withdrawMessageMutation,
  stopSessionCliTaskMutation,
  listModelsOptions,
  listSessionMonitorsOptions,
  listSessionsOptions,
  listBotsOptions,
  listProjectsOptions,
  listBotRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { mergeHistory, retryMessage, retryRequest, runningStatusLabel } from "../lib/session-state";
import { useMarkSeen } from "../lib/session-seen";
import { useSessionStream } from "../lib/session-stream";
import { errorText, refreshSessions, refreshBoardAttention } from "../lib/queries";
import { botModel, findModel } from "../lib/bot";
import { useComposerDraft } from "../lib/app-state";
import { useDraftAttachments } from "../lib/attachments";
import { isEventSession, sessionTime } from "../lib/sessions";
import { effectiveSessionCwd, effectiveSessionRunner } from "../lib/workdir";
import { providerKind } from "../components/provider-logo";
import { SessionMonitors } from "../components/session-monitors";
import {
  ContextRing,
  resolveContextUsage,
  SessionLocation,
  SessionModel,
  sessionSettingsSaveKey,
} from "../components/session-settings";
import { sessionRunnerSaveKey, useUnconfirmedLocation } from "../components/session-runner";
import {
  sessionDraftEvent,
  putSessionDraft,
  takeSessionDraft,
  takeMainSessionDraft,
} from "../lib/session-draft";
import {
  ArtifactPreviewVisibility,
  playHaptic,
  QuickAskHandoffContext,
  type QuickAskHandoff,
} from "../lib/native-host";
import { useChatWidth } from "../lib/chat-width";
import { hasOpenOverlay, isEditable, isPlainKey } from "../lib/keyboard";
import { usePinnedScroll } from "../lib/use-pinned-scroll";
import { Composer } from "../components/composer";
import { automationResultsOptions, useDismissResults, useReadResultsOnOpen } from "../lib/automation-results";
import { hasContext, useClearContext, LoadEarlierButton } from "../components/timeline-actions";
import { QuestionCard } from "../components/bot/question-card";
import { GenUIActionContext } from "../components/bot/genui-context";
import { ThreadContext } from "../components/bot/thread";
import {
  RetryNotice,
  Transcript,
  type MessageActions,
  type QueuedActions,
} from "../components/bot/transcript";
import type { SlashCommand } from "../components/slash-commands";
import { ModelPicker } from "../components/model-picker";
import { Failure, Loading } from "../components/feedback";
import { InsetCard, MainPane, Note } from "../components/page";
import { ScrollFadeOverlay, useScrollFade } from "../components/scroll-fade";
import { Button } from "../components/ui/button";
import { cn, newId } from "../lib/utils";

export { QuickAskHandoffContext, type QuickAskHandoff };

const welcomeLinkClass =
  "flex h-full flex-col gap-1 px-4 py-3 text-sm text-foreground focus-visible:-outline-offset-2 focus-visible:ring-2 focus-visible:ring-ring";

export function SessionPage({ sessionId, readOnly }: { sessionId?: number; readOnly?: boolean }) {
  const botId = useBotId();
  const settings = useBotSettings(botId);

  return settings.isPending ? (
    <MainPane>
      <Loading className="p-4 sm:p-6" />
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
    <Session key={sessionId} sessionId={sessionId} settings={settings.data} readOnly={readOnly} />
  ) : (
    <MainTimeline settings={settings.data} />
  );
}

export function MainTimeline({
  settings,
  visible = true,
  mainId,
  mode = "default",
}: {
  settings: Settings;
  visible?: boolean;
  mainId?: number;
  mode?: "default" | "quick-ask";
}) {
  const botId = useBotId();
  const main = useQuery({ ...getMainSessionOptions({ path: { botId } }), enabled: !mainId });

  if (mainId)
    return (
      <Session
        key={mainId}
        sessionId={mainId}
        settings={settings}
        main
        visible={visible}
        surfaceMode={mode}
      />
    );

  return main.isPending ? (
    <MainPane>
      <Loading label="Loading the main chat" className="p-4 sm:p-6" />
    </MainPane>
  ) : main.isError ? (
    <MainPane>
      <Failure title="Could not open the timeline" error={main.error} retry={() => void main.refetch()} />
    </MainPane>
  ) : (
    <Session
      key={main.data.id}
      sessionId={main.data.id}
      settings={settings}
      main
      visible={visible}
      surfaceMode={mode}
    />
  );
}

function ForkOrigin({ origin }: { origin: NonNullable<SessionInfo["forkedFrom"]> }) {
  const botId = useBotId();
  const name = origin.main ? "Main" : origin.title || "a session";

  return (
    <div className="flex items-start gap-2.5 rounded-md bg-muted px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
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

function Session({
  sessionId,
  settings,
  main = false,
  visible = true,
  readOnly = false,
  surfaceMode = "default",
}: {
  sessionId: number;
  settings: Settings;
  main?: boolean;
  visible?: boolean;
  readOnly?: boolean;
  surfaceMode?: "default" | "quick-ask";
}) {
  const botId = useBotId();
  const quickAsk = surfaceMode === "quick-ask";
  const quickAskHandoff = useContext(QuickAskHandoffContext);
  const previewVisible = useContext(ArtifactPreviewVisibility) && visible;
  const chatWidth = useChatWidth();

  const { session, state, setState, previewItems, queued, setQueued, connection, streamError, reconnect } =
    useSessionStream(sessionId, main, !quickAsk || visible);

  const hasSession = Boolean(session.data) && !session.isPlaceholderData;
  const confirmedSession = hasSession ? session.data : undefined;
  const activity = confirmedSession?.activity?.state;
  const waitingForRunner = activity === "offline";
  const [waitingSession, setWaitingSession] = useState<number>();
  const resuming = waitingSession === sessionId && activity === "running";
  const nextWaiting = waitingForRunner || resuming ? sessionId : undefined;

  if (waitingSession !== nextWaiting) setWaitingSession(nextWaiting);

  const projectId = confirmedSession?.projectId;
  const { resource, projectLoading } = useProjectRoutes();

  const { pathname, href } = useLocation({
    select: (location) => ({ pathname: location.pathname, href: location.href }),
  });

  const isAutomation = confirmedSession?.channel === "automation";
  const eventSession = readOnly || isEventSession(confirmedSession);

  // Only Bot Main uses preview-driven mark-seen when visible; Project Main keeps ordinary Session semantics.
  const isBotMain = main || confirmedSession?.main === true;

  useMarkSeen(botId, sessionId, !eventSession && (!isBotMain || visible), isBotMain);

  const refetchSession = session.refetch;

  // The live stream carries native events only. The question changes in the control store when its answer
  // ends (pushed by change-stream), so keep a light 5s foreground fallback while an answer waits.
  const answerWaiting = confirmedSession?.question?.status === "answered";

  useEffect(() => {
    if (!answerWaiting || !visible || eventSession) return;

    const poll = () => {
      if (!document.hidden) void refetchSession({ cancelRefetch: false });
    };

    const timer = setInterval(poll, 5000);
    document.addEventListener("visibilitychange", poll);

    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [answerWaiting, eventSession, refetchSession, visible]);

  // Both Main views stop the observed run. Only Bot Main sets Session.main.
  const projects = useQuery({ ...listProjectsOptions(), enabled: !!confirmedSession?.projectId });

  const displayBot = projectBot(settings.bot, projects.data?.projects, projectId);

  const isMain =
    main ||
    confirmedSession?.main === true ||
    projects.data?.projects.some((p) => p.mainSessionId === confirmedSession?.id);

  const health = useQuery(getHealthOptions());
  const memory = health.data ? `${health.data.dataDir}/memory` : undefined;
  const draftState = useComposerDraft(main ? undefined : sessionId);
  const draft = draftState.text;
  const setDraft = draftState.setText;
  const retry = draftState.retry;

  const [jump, setJump] = useState(false);

  const threads = useMemo(
    () => ({
      children: state.children,
      connection,
    }),
    [state.children, connection],
  );

  const [announcement, setAnnouncement] = useState("");
  const clear = useClearContext(sessionId, state.running, () => setAnnouncement("Context cleared."));
  const wasRunning = useRef(false);
  const scroller = useRef<HTMLDivElement>(null);
  const scroll = usePinnedScroll();
  const transcriptScrolled = useScrollFade(scroller);
  const queryClient = useQueryClient();
  const send = useMutation(sendMessageMutation());
  const models = useQuery(listModelsOptions());
  const files = useDraftAttachments(draftState, sessionId);

  const applyDraft = useEffectEvent((text: string, sharedFiles: File[]) => {
    if (text) setDraft((prior) => (prior ? `${prior}\n\n${text}` : text));

    if (sharedFiles.length) files.add(sharedFiles);
  });

  useEffect(() => {
    if (eventSession) return;

    function receive() {
      const shared = main && hasSession ? takeMainSessionDraft(botId) : undefined;
      const text = [takeSessionDraft(botId, sessionId), shared?.text].filter(Boolean).join("\n\n");

      applyDraft(text, shared?.files ?? []);
    }

    receive();
    window.addEventListener(sessionDraftEvent, receive);

    return () => window.removeEventListener(sessionDraftEvent, receive);
  }, [botId, sessionId, main, hasSession, eventSession]);

  // A session with its own model sends with that model, not the bot's.
  const own = confirmedSession?.settings;

  const model = own?.modelId
    ? findModel(own.provider ?? "", own.modelId, models.data?.models)
    : botModel(settings.bot, models.data?.models);

  const fallback = findModel(
    settings.bot.fallbackProvider,
    settings.bot.fallbackModelId,
    models.data?.models,
  );

  const effectiveModelProvider = own?.modelId ? own.provider : settings.bot.provider;
  useCurrentCLI(visible && !eventSession, hasSession ? effectiveModelProvider : undefined);

  const provider = settings.providers.find((p) => p.id === effectiveModelProvider);
  const group = settings.providerGroups.find((item) => item.members.includes(effectiveModelProvider ?? ""));
  const bindingProviderId = confirmedSession?.cliProviderId;

  const bindingProvider =
    bindingProviderId && group?.members.includes(bindingProviderId)
      ? settings.providers.find((p) => p.id === bindingProviderId)
      : undefined;

  const cliProvider = provider?.api === "oar" ? (bindingProvider ?? provider) : undefined;

  const isCli = !eventSession && Boolean(cliProvider);
  const canCompact = !isCli || Boolean(cliProvider?.cliCapabilities?.compact);
  const canSteer = !isCli || Boolean(cliProvider?.cliCapabilities?.steer);

  const effectiveRunner = confirmedSession ? effectiveSessionRunner(confirmedSession) : "local";

  const effectiveCwd = confirmedSession ? effectiveSessionCwd(confirmedSession) : "";
  const modelReady = model.ok || Boolean(isCli && group) || (!isCli && fallback.ok);

  // Withdrawing an answer opens its question again.
  const withdraw = useMutation({ ...withdrawMessageMutation(), onSuccess: () => void refetchSession() });
  const stopCliTask = useMutation(stopSessionCliTaskMutation());

  const withdrawPending = withdraw.isPending;

  const actionHandlersRef = useRef({
    editQueued: (_id: string) => {},
    removeQueued: (_id: string) => {},
    steerQueuedNow: (_id: string) => {},
    fork: (_entryId: number, _before: boolean, _text?: string, _runnerId?: string) => {},
    retry: (_index: number) => {},
  });

  // The native queue plus any unadmitted DB-pending user submissions can be withdrawn.
  const queuedIds = useMemo(() => {
    const ids = new Set<string>();

    for (const item of state.items) {
      if (item.kind === "user" && item.queued) ids.add(item.id);
    }

    for (const item of state.pendingQueue) ids.add(item.id);

    return ids;
  }, [state.items, state.pendingQueue]);

  const queuedActions = useMemo<QueuedActions | undefined>(() => {
    if (queuedIds.size === 0) return undefined;

    return {
      ids: queuedIds,
      waitingForRunner,
      pending: withdrawPending,
      // Edit does not keep the queue position. The text returns to the box and sends again as a new message.
      edit: (id) => actionHandlersRef.current.editQueued(id),
      remove: (id) => actionHandlersRef.current.removeQueued(id),
      steerNow:
        !waitingForRunner && canSteer && state.running
          ? (id) => actionHandlersRef.current.steerQueuedNow(id)
          : undefined,
    };
  }, [queuedIds, withdrawPending, canSteer, state.running, waitingForRunner]);

  const abort = useMutation({
    ...abortSessionMutation(),
    onMutate: () => playHaptic("warning"),
    onSuccess: async () => {
      if (!isMain) setQueued([]);
      await Promise.all([refreshSessions(botId), refetchSession()]);
    },
  });

  // Announce the start and the end of a run once each, not each streamed token.
  // Session detail/list refresh on run end is owned by useSessionStream so it runs once.
  useEffect(() => {
    if (state.running && !wasRunning.current) setAnnouncement("The bot is working.");

    if (!state.running && wasRunning.current) {
      setAnnouncement("The bot finished.");
      // A finished run may have created or ended a monitor.
      void queryClient.invalidateQueries({
        queryKey: listSessionMonitorsOptions({ path: { botId, sessionId } }).queryKey,
      });
    }

    wasRunning.current = state.running;
  }, [state.running, queryClient, botId, sessionId]);

  const compact = useMutation(compactSessionMutation());
  const failedCompact = useRef<{ sessionId: number; instructions: string; id: string } | null>(null);
  const cliCompactPending = isCli && compact.isPending;

  const items = useMemo(
    () => [
      ...state.items,
      ...state.pendingQueue.filter((item) => !state.items.some((remote) => remote.id === item.id)),
      ...queued.filter(
        (item) =>
          !state.items.some((remote) => remote.id === item.id) &&
          !state.pendingQueue.some((pendingItem) => pendingItem.id === item.id),
      ),
      ...(cliCompactPending
        ? [
            {
              kind: "boundary" as const,
              id: "cli-compact-pending",
              boundary: "compaction" as const,
              status: "pending" as const,
            },
          ]
        : []),
    ],
    [state.items, state.pendingQueue, queued, cliCompactPending],
  );

  const chatPane = useRef<HTMLDivElement>(null);
  const footerRef = useRef<HTMLDivElement>(null);
  const locationTriggerRef = useRef<HTMLButtonElement>(null);
  const [locationOpen, setLocationOpen] = useState(false);
  const [revealedPendingKey, setRevealedPendingKey] = useState<string | null>(null);

  const [savedReceipt, setSavedReceipt] = useState<{
    id: string;
    answer: string;
    collapsing: boolean;
  } | null>(null);

  const [composerFocusRequest, setComposerFocusRequest] = useState(0);

  // Leave the classic scrollbar space outside both the composer and the Jump control.
  const [gutter, setGutter] = useState(0);

  const keepFocusedInputVisible = useCallback(() => {
    const footer = footerRef.current;

    if (!footer) return;

    const active = document.activeElement;

    if (!(active instanceof HTMLElement) || !isEditable(active) || !footer.contains(active)) return;

    let container: HTMLElement | null = active.parentElement;

    while (container && footer.contains(container)) {
      if (container.scrollHeight > container.clientHeight + 1) {
        const overflowY = getComputedStyle(container).overflowY;

        if (overflowY === "auto" || overflowY === "scroll") break;
      }

      if (container === footer) {
        container = null;
        break;
      }

      container = container.parentElement;
    }

    if (!container) return;

    const target = active.closest<HTMLElement>("form") ?? active;
    const targetRect = target.getBoundingClientRect();
    const containerRect = container.getBoundingClientRect();

    // When the form itself is the scrolling container, probe the focused input so scrolling still engages.
    const probe =
      container !== target && targetRect.height <= containerRect.height
        ? targetRect
        : active.getBoundingClientRect();

    if (probe.bottom > containerRect.bottom) {
      container.scrollTop += probe.bottom - containerRect.bottom;
    } else if (probe.top < containerRect.top) {
      container.scrollTop -= containerRect.top - probe.top;
    }
  }, []);

  useLayoutEffect(() => {
    const pane = chatPane.current;
    const container = scroller.current;
    const transcript = container?.firstElementChild;

    if (!pane || !container || !transcript) return;

    const measure = () => {
      if (scroll.pinned.current) scroll.scrollToBottom(container);
      setGutter(container.offsetWidth - container.clientWidth);
      keepFocusedInputVisible();
    };

    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(pane);
    observer.observe(transcript);
    observer.observe(container);

    return () => observer.disconnect();
  }, [scroll, keepFocusedInputVisible]);

  const openQuestion = confirmedSession?.question?.status === "open" ? confirmedSession.question : undefined;
  const openQuestionId = openQuestion?.id;
  const [previousOpenQuestionId, setPreviousOpenQuestionId] = useState(openQuestionId);

  if (openQuestionId !== previousOpenQuestionId) {
    setPreviousOpenQuestionId(openQuestionId);

    if (openQuestionId && savedReceipt) setSavedReceipt(null);
  }

  useEffect(() => {
    if (!savedReceipt) return;

    const timer = setTimeout(
      () => setSavedReceipt(savedReceipt.collapsing ? null : { ...savedReceipt, collapsing: true }),
      savedReceipt.collapsing ? 240 : 900,
    );

    return () => clearTimeout(timer);
  }, [savedReceipt]);

  const blank =
    !eventSession &&
    !openQuestion &&
    !savedReceipt &&
    !items.length &&
    !state.notifications?.entries.length &&
    state.historyBefore === undefined &&
    connection === "ready";

  const bots = useQuery(listBotsOptions());

  const channelsRunning = bots.data?.bots.find((item) => item.id === botId)?.activity?.runningChannels ?? 0;

  const sessions = useQuery({
    ...listSessionsOptions({ path: { botId } }),
    enabled: hasSession && blank,
  });

  const recent = (sessions.data?.sessions ?? [])
    .filter((item) => !item.main && item.id !== sessionId && item.botId === undefined)
    .sort((a, b) => b.updatedAt - a.updatedAt)
    .slice(0, 3);

  const latest = recent[0];

  const unconfirmed = useUnconfirmedLocation(sessionId);
  const savingModel = useIsMutating({ mutationKey: sessionSettingsSaveKey(sessionId) }) > 0;

  const locationPending = useIsMutating({ mutationKey: sessionRunnerSaveKey(sessionId) }) > 0;

  const runnerBlock = locationPending
    ? "Saving the location…"
    : unconfirmed
      ? "Confirm the session location before you send."
      : undefined;

  const settingsPending = locationPending || savingModel;

  const chooseModel = (
    <button
      type="button"
      className="font-medium text-sidebar-accent-foreground underline dex-touch-row"
      disabled={savingModel}
    >
      Choose a model
    </button>
  );

  const sendPaused = connection !== "ready" || session.isError;

  const reason = !modelReady
    ? "Choose an available model before you send."
    : savingModel
      ? "Saving the Session settings…"
      : runnerBlock;

  const continueRun = useMutation({
    ...continueSessionMutation(),
    onSuccess: () => void refreshSessions(botId),
  });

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
  const runnerList = useMemo(() => runners.data?.runners ?? [], [runners.data?.runners]);

  const runnerNames = useMemo(() => new Map(runnerList.map((env) => [env.id, env.name])), [runnerList]);

  const runnerName = (id: string) =>
    runnerList.find((env) => env.id === id)?.name ?? (id === "local" ? "Local" : id);

  const forkPending = fork.isPending;

  // A fork opens as its own Session. Edit in new session carries the message text, not its attachments.
  const messageActions = useMemo<MessageActions>(
    () => ({
      pending: forkPending,
      forkTargets: runnerList.filter((env) => env.id !== effectiveRunner),
      fork: (entryId, before, text, runnerId) =>
        actionHandlersRef.current.fork(entryId, before, text, runnerId),
    }),
    [forkPending, runnerList, effectiveRunner],
  );

  const error =
    send.error ?? abort.error ?? continueRun.error ?? compact.error ?? fork.error ?? stopCliTask.error;

  const empty = !hasContext(items);

  const compactCommand: SlashCommand = {
    name: "compact",
    args: isCli ? "" : "[what to keep]",
    help: isCli
      ? "Summarize older messages to free context."
      : "Summarize older messages to free context. Text after the command says what to keep.",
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

      if (isCli) void refetchSession();

      return true;
    },
  };

  const compactUnavailable = !canCompact
    ? cliProvider?.cliCapabilities
      ? (cliProvider.cliCapabilities.compactReason ?? "This runtime does not support manual compaction.")
      : "Use /clear or switch to an API model."
    : isCli && state.running
      ? "Wait for the reply to finish before compacting."
      : undefined;

  const commands: SlashCommand[] = [
    {
      name: "clear",
      aliases: ["new"],
      args: "[handoff]",
      help: "Start a new context. Text after the command is carried into it.",
      unavailable: empty ? "The context is already empty." : undefined,
      run: (handoff) => clear.submit(handoff),
    },
    compactUnavailable ? { ...compactCommand, unavailable: compactUnavailable } : compactCommand,
  ];

  const compacting =
    compact.isPending ||
    state.cli?.phase === "compacting" ||
    items.some(
      (item) => item.kind === "boundary" && item.boundary === "compaction" && item.status === "pending",
    );

  const lastBoundary = items.findLast(
    (item): item is BoundaryItem & { kind: "boundary" } =>
      item.kind === "boundary" &&
      (item.boundary === "compaction" || item.boundary === "reset") &&
      item.status !== "pending" &&
      item.status !== "queued",
  );

  const contextUsage = resolveContextUsage(
    isCli,
    items,
    session.data?.cliUsage,
    settings.bot.contextWindow ??
      settings.contextWindow ??
      (model.ok ? model : fallback).model?.contextWindow,
  );

  async function sendText(
    text: string,
    attachments: Attachment[],
    answersQuestionId?: string,
    mode: MessageInput["mode"] = "followUp",
    clearDraftOnSuccess = true,
    attempt = newId(),
    onStarted?: () => void,
  ) {
    if (sendPaused) throw new Error("Wait for the chat to reconnect.");

    if (runnerBlock || settingsPending) throw new Error(reason ?? "Saving session settings");
    abort.reset();
    continueRun.reset();
    compact.reset();
    fork.reset();
    const ids = attachments.map((a) => a.id);

    const body = retryRequest(retry.get()?.body, {
      id: newId(),
      text,
      attachments: ids,
      answersQuestionId,
      mode,
    });

    retry.set({ body, attachments, attempt });
    onStarted?.();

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
        setSavedReceipt({ id: answersQuestionId, answer: text, collapsing: false });
        setComposerFocusRequest((value) => value + 1);
      }

      const owns = retry.get()?.attempt === attempt;

      retry.clear(attempt);

      if (owns) {
        if (clearDraftOnSuccess) setDraft((current) => (current.trim() === text ? "" : current));
        files.sent(ids);
      }

      // A plain message leaves the question as it was; refresh session lists in the background.
      if (answersQuestionId) {
        await Promise.all([refreshSessions(botId), refetchSession(), refreshBoardAttention()]);
      } else {
        void refreshSessions(botId);
      }
    } catch (cause) {
      setQueued((previous) => previous.filter((item) => item.id !== body.id));

      // A refused answer means the question closed meanwhile.
      if (answersQuestionId) void refetchSession();

      throw cause;
    }
  }

  async function sendFromComposer(text: string, mode: MessageInput["mode"] = "followUp") {
    const previousDraft = draft;
    const attempt = newId();
    let started = false;
    setDraft("");
    scroll.pinToBottom(scroller.current);
    setJump(false);

    try {
      await sendText(text, files.ready, undefined, mode, false, attempt, () => {
        started = true;
      });
    } catch (cause) {
      if (!started || retry.get()?.attempt === attempt) {
        if (draftState.literal) draftState.setLiteralText(previousDraft, "");
        else setDraft((current) => (current ? current : previousDraft));
      }

      throw cause;
    }
  }

  useLayoutEffect(() => {
    actionHandlersRef.current = {
      editQueued: (id) =>
        withdraw.mutate(
          { path: { botId, sessionId, messageId: id } },
          {
            onSuccess: (message) => {
              if (message.text) {
                draftState.setLiteralText((prior) =>
                  prior.trim() ? `${message.text}\n\n${prior}` : message.text,
                );
              }

              files.restore(message.attachments);
            },
          },
        ),
      removeQueued: (id) => withdraw.mutate({ path: { botId, sessionId, messageId: id } }),
      steerQueuedNow: (id) =>
        withdraw.mutate(
          { path: { botId, sessionId, messageId: id } },
          {
            onSuccess: (message) => {
              void sendText(message.text, message.attachments, undefined, "steer").catch(() => {});
            },
          },
        ),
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

              if (quickAsk && quickAskHandoff) {
                await refreshSessions(botId);
                quickAskHandoff.openSession(botId, created.sessionId, text || undefined);

                return;
              }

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
      retry: (index) => {
        if (isCli) return;

        const item = items[index];

        // The run already holds the message, so native continue answers it without a second copy.
        if (item?.kind === "error" && item.failure) {
          abort.reset();
          continueRun.mutate({ path: { botId, sessionId }, body: { id: newId() } });

          return;
        }

        const previous = retryMessage(state.items, index);

        if (previous?.kind === "user") {
          retry.set(undefined);
          void sendText(previous.text, previous.attachments ?? []).catch(() => {});
        }
      },
    };
  });

  const retryText = useCallback((index: number) => actionHandlersRef.current.retry(index), []);

  const running = state.running;
  const pendingKey = openQuestion ? `q:${openQuestion.id}` : null;
  const nextRevealedKey = revealedPendingKey === pendingKey ? revealedPendingKey : null;

  if (nextRevealedKey !== revealedPendingKey) setRevealedPendingKey(nextRevealedKey);

  const composerRevealed = Boolean(pendingKey && nextRevealedKey === pendingKey);
  const hideComposer = Boolean(pendingKey) && !composerRevealed;
  const [wasComposerHidden, setWasComposerHidden] = useState(hideComposer);
  const [questionFocusUnclaimed, setQuestionFocusUnclaimed] = useState(false);

  if (hideComposer !== wasComposerHidden) {
    setWasComposerHidden(hideComposer);
    setQuestionFocusUnclaimed(hideComposer);
  }

  if ((!visible || (hideComposer && !locationPending)) && locationOpen) setLocationOpen(false);

  const stoppable = isMain
    ? connection === "ready" && running && Boolean(state.runTarget)
    : running || items.some((item) => item.kind === "user" && item.queued) || confirmedSession?.busy === true;

  function handleStop() {
    if (!sessionId) return;

    if (isMain) {
      if (connection !== "ready" || !running || !state.runTarget) return;

      abort.mutate({ path: { botId, sessionId }, query: { runTarget: state.runTarget } });
    } else {
      abort.mutate({ path: { botId, sessionId } });
    }
  }

  const stopFromKeyboard = useEffectEvent((event: KeyboardEvent) => {
    if (!visible || !hasSession || eventSession || !running || !stoppable || pending) return;

    if (event.key !== "Escape" || event.repeat || !isPlainKey(event) || hasOpenOverlay()) return;

    event.preventDefault();
    handleStop();
  });

  useEffect(() => {
    if (!visible || !hasSession || eventSession || quickAsk) return;

    // Let the focused control consume Escape before the chat handles it.
    const onKeyDown = (event: KeyboardEvent) => stopFromKeyboard(event);
    window.addEventListener("keydown", onKeyDown);

    return () => window.removeEventListener("keydown", onKeyDown);
  }, [visible, hasSession, eventSession, quickAsk]);

  function toggleComposer() {
    if (!pendingKey) return;
    const revealing = revealedPendingKey !== pendingKey;
    setRevealedPendingKey(revealing ? pendingKey : null);

    if (revealing) setComposerFocusRequest((value) => value + 1);
  }

  const composer = !hasSession ? null : (
    <>
      <div className="dex-chat-notices @container mb-2 flex min-h-0 flex-col gap-2 empty:hidden">
        {isAutomation ? <AutomationResultStrip sessionId={sessionId} /> : null}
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
              const failed = retry.get();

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
              <strong className="font-medium">Context not cleared.</strong> {displayBot.name} is working. Wait
              for the reply or stop it, then try again.
            </Note>
          </div>
        ) : null}
        {clear.error ? <Failure title="Could not clear context" error={clear.error} /> : null}
        {isCli &&
        confirmedSession?.cliProviderId &&
        confirmedSession.cliProviderId !== effectiveModelProvider ? (
          <p className="px-2 text-xs text-muted-foreground">
            CLI provider: {bindingProvider?.name ?? confirmedSession.cliProviderId}
          </p>
        ) : null}
        {isCli && confirmedSession?.cliHandoff ? (
          <p className="px-2 text-xs text-muted-foreground">
            The next message starts a new CLI session with this conversation as context.
          </p>
        ) : null}
        {isCli && state.cli?.tasks?.length ? (
          <div
            role="status"
            aria-label="Active tasks"
            className="flex flex-col gap-1.5 rounded-lg border bg-card px-3 py-2 text-xs"
          >
            {state.cli.tasks.map((task) => (
              <div key={task.id} className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-2">
                  <span className="size-1.5 shrink-0 rounded-full bg-primary" aria-hidden />
                  <span className="truncate font-medium text-foreground">
                    {task.description || `${task.type} task`}
                  </span>
                  <span className="shrink-0 text-muted-foreground">{task.status}</span>
                </div>
                {state.cli?.canStopTask ? (
                  <Button
                    type="button"
                    size="xs"
                    variant="secondary"
                    disabled={stopCliTask.isPending}
                    onClick={() => stopCliTask.mutate({ path: { botId, sessionId, taskId: task.id } })}
                  >
                    Stop
                  </Button>
                ) : null}
              </div>
            ))}
          </div>
        ) : null}
        {confirmedSession ? (
          <SessionMonitors sessionId={confirmedSession.id} visible={visible} ready={connection === "ready"} />
        ) : null}
        {openQuestion ? (
          <QuestionCard
            key={openQuestion.id}
            question={openQuestion}
            botName={displayBot.name}
            pending={sendPaused || send.isPending || !!runnerBlock || settingsPending}
            autoFocus={visible && !composerRevealed}
            focusUnclaimed={questionFocusUnclaimed}
            stoppable={stoppable}
            stopPending={pending}
            composerRevealed={composerRevealed}
            answer={(text) => void sendText(text, [], openQuestion.id).catch(() => {})}
            onStop={handleStop}
            onToggleComposer={toggleComposer}
          />
        ) : savedReceipt ? (
          <div
            key={savedReceipt.id}
            role="status"
            data-question-receipt
            className="dex-receipt-collapse shrink-0"
            data-collapsed={savedReceipt.collapsing ? "true" : "false"}
          >
            <div className="min-h-0 overflow-hidden">
              <InsetCard className="flex items-center gap-2 px-3 py-2 dex-touch:px-3 dex-touch:py-2">
                <Check aria-hidden className="size-4 shrink-0 text-green" />
                <span className="shrink-0 text-sm font-medium text-green">Answer saved</span>
                <span className="min-w-0 truncate text-sm text-muted-foreground">{savedReceipt.answer}</span>
              </InsetCard>
            </div>
          </div>
        ) : null}
      </div>
      {hideComposer ? null : (
        <Composer
          controls={
            confirmedSession ? (
              <>
                <SessionModel session={confirmedSession} settings={settings} />
                <SessionLocation
                  session={confirmedSession}
                  settings={settings}
                  triggerRef={locationTriggerRef}
                  cwd={effectiveCwd}
                  runnerName={runnerName(effectiveRunner)}
                  quiet={effectiveRunner === "local" && !effectiveCwd && !isCli}
                  open={visible && locationOpen}
                  onOpenChange={setLocationOpen}
                />
              </>
            ) : null
          }
          contextControl={
            confirmedSession ? (
              <ContextRing
                usage={contextUsage}
                botId={botId}
                sessionId={sessionId}
                modelName={(model.ok ? model : fallback).label}
                provider={providerKind(
                  model.ok || !fallback.ok
                    ? provider
                    : settings.providers.find((p) => p.id === settings.bot.fallbackProvider),
                )}
                compacting={compacting}
                compactOutcome={lastBoundary?.boundary === "compaction" ? lastBoundary : undefined}
                onCompact={
                  canCompact && !empty && !running && !pending && !compacting
                    ? async () => {
                        await compactCommand.run("");
                      }
                    : undefined
                }
              />
            ) : null
          }
          commands={commands}
          fix={
            modelReady ? (
              runnerBlock && !settingsPending ? (
                <button
                  type="button"
                  className="font-medium text-sidebar-accent-foreground underline dex-touch-row"
                  onClick={() => setLocationOpen(true)}
                >
                  Open Runner settings
                </button>
              ) : null
            ) : settings.providers.length ? (
              settings.bot.settingsReadOnly ? (
                confirmedSession ? (
                  <SessionModel session={confirmedSession} settings={settings} trigger={chooseModel} />
                ) : null
              ) : (
                <ModelPicker trigger={chooseModel} />
              )
            ) : (
              <Link
                className="inline-flex items-center font-medium text-sidebar-accent-foreground underline dex-touch-row"
                to="/settings/providers"
                state={settingsReturnState(pathname, href)}
              >
                Add a provider
              </Link>
            )
          }
          files={files}
          running={running}
          queueOnly={!canSteer}
          stoppable={stoppable}
          pending={pending}
          disabledReason={reason}
          sendPaused={sendPaused}
          placeholder={`Message ${displayBot.name}`}
          visible={visible}
          focusRequest={composerFocusRequest}
          onSend={(text, mode) => sendFromComposer(text, mode)}
          onStop={handleStop}
          text={draft}
          literal={draftState.literal}
          onExpandPrompt={draftState.setLiteralText}
          onTextChange={setDraft}
        />
      )}
    </>
  );

  const sendReplyRef = useRef(sendText);

  useEffect(() => {
    sendReplyRef.current = sendText;
  });

  const canWrite = hasSession && !eventSession && !sendPaused;
  const canReplyGenUI = canWrite && !reason;

  const genUIActions = useMemo(
    () => ({
      interactive: canReplyGenUI,
      onReply: (text: string) => sendReplyRef.current(text, []),
    }),
    [canReplyGenUI],
  );

  const runningLabel =
    running && !state.retry ? runningStatusLabel(items, displayBot.name, state.cli) : undefined;

  const showingPreview = connection !== "ready" && items.length === 0 && Boolean(previewItems?.length);
  const displayedItems = showingPreview && previewItems ? previewItems : items;

  const transcript =
    sessionId && session.isPending && !showingPreview ? (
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
        <Link
          className="text-sm font-medium text-sidebar-accent-foreground underline"
          to="/b/$botId"
          params={{ botId }}
        >
          Open timeline
        </Link>
      </div>
    ) : (
      <>
        {connection === "connecting" && !showingPreview ? (
          <p role="status" className="px-1 text-sm text-muted-foreground">
            Connecting to the chat…
          </p>
        ) : connection === "error" ? (
          <div role="alert" className="flex flex-col gap-2 rounded-md bg-orange-tint px-3.5 py-3 text-xs">
            <div className="flex items-center gap-2 font-medium text-foreground">
              <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-orange-solid" />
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
        {confirmedSession?.forkedFrom ? <ForkOrigin origin={confirmedSession.forkedFrom} /> : null}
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
              items={displayedItems}
              notifications={showingPreview ? undefined : state.notifications?.entries}
              running={showingPreview ? false : running}
              retry={retryText}
              canRetry={canWrite && !isCli && !reason && !pending}
              memory={memory}
              runners={runnerNames}
              queuedActions={canWrite ? queuedActions : undefined}
              messageActions={canWrite ? messageActions : undefined}
            />
          </GenUIActionContext.Provider>
        </ArtifactPreviewVisibility.Provider>
        {state.retry && !isCli ? <RetryNotice retry={state.retry} /> : null}
        {waitingForRunner ? (
          <div role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <SessionStatusIcon state="offline" />
            Waiting for Runner. Messages will resume in order when it reconnects.
          </div>
        ) : runningLabel ? (
          <div className="flex min-h-6 items-center gap-2 text-sm text-muted-foreground">
            <BotAvatar bot={displayBot} size={24} thinking />
            {resuming ? <span role="status">Runner reconnected. {runningLabel}</span> : runningLabel}
          </div>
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
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-sidebar lg:bg-card"
    >
      <ThreadContext.Provider value={threads}>
        <div className="relative flex min-h-0 flex-1">
          <div ref={chatPane} className="flex min-w-0 flex-1 flex-col">
            <div className={cn("dex-scroll-fade-host relative flex min-h-0 flex-1", blank && "hidden")}>
              <div
                ref={scroller}
                data-transcript-scroll
                className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-4 sm:px-6"
                onScroll={() => {
                  const el = scroller.current;

                  if (el) setJump(!scroll.onScroll(el));
                }}
              >
                {/* The padding sits outside the width cap, as for the composer, so both share one column. */}
                <div
                  className={cn(
                    "dex-transcript-inner mx-auto flex min-h-full w-full flex-col justify-end gap-2 py-8",
                    chatWidth === "wide" ? "max-w-[1280px]" : "max-w-[760px]",
                  )}
                >
                  {eventSession && displayedItems.length === 0 && connection === "ready" ? (
                    <p className="text-sm text-muted-foreground">No Event Session activity yet.</p>
                  ) : null}
                  {transcript}
                </div>
              </div>
              <ScrollFadeOverlay visible={transcriptScrolled} surface="card" />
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
                      scroll.pinToBottom(scroller.current);
                      setJump(false);
                    }}
                  >
                    <ArrowDown aria-hidden className="size-4" />
                  </Button>
                </div>
              ) : null}
            </div>
            {hasSession && !eventSession ? (
              <div
                ref={footerRef}
                onFocusCapture={() => requestAnimationFrame(keepFocusedInputVisible)}
                className={cn(
                  "dex-chat-footer flex max-h-full shrink-0 flex-col px-4 pb-3 pt-2 lg:px-6 lg:pb-5 lg:pt-3",
                  !blank && "bg-sidebar lg:bg-card",
                  openQuestion && "overflow-y-auto overscroll-contain",
                  blank && "min-h-0 flex-1 overflow-y-auto overscroll-contain",
                )}
                style={gutter ? { marginRight: gutter } : undefined}
              >
                <div
                  className={cn(
                    "relative mx-auto w-full",
                    blank ? "my-auto" : "flex min-h-0 flex-1 flex-col",
                    chatWidth === "wide" ? "max-w-[1280px]" : "max-w-[760px]",
                  )}
                >
                  {blank ? (
                    <div className="dex-rise-in mb-6 px-2 text-center">
                      <div className="dex-empty-halo relative mx-auto mb-4 flex w-fit items-center justify-center">
                        <BotAvatar
                          bot={displayBot}
                          size={72}
                          className="relative size-18 rounded-3xl border-2 border-popover shadow-inset-card text-2xl"
                        />
                      </div>
                      <p className="font-display text-4xl leading-dex-display font-dex-display tracking-[-0.035em] text-balance text-foreground">
                        {`What should ${displayBot.name} do?`}
                      </p>
                      <p className="mt-2 max-w-md mx-auto text-dex-prose leading-relaxed text-muted-foreground">
                        Dex can search, write, and track work on your Board.
                      </p>
                      {!isMain && (
                        <p className="mt-2 text-sm leading-relaxed text-muted-foreground">
                          This session has its own context.
                        </p>
                      )}
                    </div>
                  ) : null}
                  {composer}
                  {blank && projectId ? (
                    <div className="mt-6 grid grid-cols-2 gap-3">
                      <InsetCard>
                        <Link
                          to="/projects/$projectId/settings"
                          params={{ projectId }}
                          state={{ returnTo: href }}
                          className={welcomeLinkClass}
                        >
                          <span className="font-medium">Project settings</span>
                          <span className="text-muted-foreground">Channels</span>
                        </Link>
                      </InsetCard>
                      {projectResources.map(({ to, label }) => (
                        <InsetCard key={to}>
                          <Link to={to} {...resource(to)} className={welcomeLinkClass}>
                            <span className="font-medium">{label}</span>
                          </Link>
                        </InsetCard>
                      ))}
                    </div>
                  ) : blank && !settings.bot.settingsReadOnly ? (
                    <>
                      <div className="mt-6 grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <InsetCard className="hover:border-input transition-colors">
                          <Link to="/b/$botId/bot" params={{ botId }} className={welcomeLinkClass}>
                            <span className="font-medium">Model</span>
                            <span className="truncate text-muted-foreground">
                              {model.ok ? model.label : "None chosen"}
                            </span>
                          </Link>
                        </InsetCard>
                        <InsetCard className="hover:border-input transition-colors">
                          <Link
                            to="/b/$botId/bot"
                            params={{ botId }}
                            hash="channels"
                            className={welcomeLinkClass}
                          >
                            <span className="font-medium">Channels</span>
                            <span className="text-muted-foreground">
                              {channelsRunning ? `${channelsRunning} connected` : "None connected"}
                            </span>
                          </Link>
                        </InsetCard>
                        <InsetCard className="hover:border-input transition-colors">
                          <Link to="/sessions" search={{ bot: botId }} className={welcomeLinkClass}>
                            <span className="font-medium">Sessions</span>
                            <span className="text-muted-foreground tabular-nums">
                              {`${sessions.data?.sessions.length ?? 0} total`}
                            </span>
                          </Link>
                        </InsetCard>
                        <InsetCard className="hover:border-input transition-colors">
                          {latest ? (
                            <Link
                              to="/b/$botId/s/$sessionId"
                              params={{ botId, sessionId: String(latest.id) }}
                              className={welcomeLinkClass}
                            >
                              <span className="truncate font-medium">{latest.title || "New session"}</span>
                              <span className="text-muted-foreground">{sessionTime(latest.updatedAt)}</span>
                            </Link>
                          ) : (
                            <Link
                              to="/board"
                              {...resource("/board")}
                              disabled={projectLoading}
                              className={welcomeLinkClass}
                            >
                              <span className="font-medium">Board</span>
                              <span className="text-muted-foreground">Automations</span>
                            </Link>
                          )}
                        </InsetCard>
                      </div>
                      {recent.length > 1 ? (
                        <InsetCard className="mt-3 divide-y divide-border">
                          {recent.slice(1).map((item) => (
                            <Link
                              key={item.id}
                              to="/b/$botId/s/$sessionId"
                              params={{ botId, sessionId: String(item.id) }}
                              className="flex items-baseline gap-3 px-3 py-2 text-sm transition-colors hover:bg-muted/40 focus-visible:-outline-offset-2 focus-visible:ring-2 focus-visible:ring-ring dex-touch-row"
                            >
                              <span className="min-w-0 flex-1 truncate text-foreground">
                                {item.title || "New session"}
                              </span>
                              <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                                {sessionTime(item.updatedAt)}
                              </span>
                            </Link>
                          ))}
                        </InsetCard>
                      ) : null}
                    </>
                  ) : null}
                </div>
              </div>
            ) : null}
          </div>
        </div>
      </ThreadContext.Provider>
      {status}
    </section>
  );
}

function AutomationResultStrip({ sessionId }: { sessionId: number }) {
  const results = useQuery(automationResultsOptions());
  const dismiss = useDismissResults();

  const matchedResults = useMemo(
    () => (results.data?.results ?? []).filter((item) => item.sessionId === sessionId),
    [results.data?.results, sessionId],
  );

  // Mark every unread result sharing this session as read (covers reuse-mode runs).
  useReadResultsOnOpen(matchedResults);

  const unhandledFailed = matchedResults.find((item) => item.outcome === "failed" && !item.dismissed);

  const hasHandledFailure =
    !unhandledFailed && matchedResults.some((item) => item.outcome === "failed" && item.dismissed);

  if (!unhandledFailed && !hasHandledFailure && !dismiss.error) return null;

  return (
    <>
      {dismiss.error ? <Failure title="Could not mark handled" error={dismiss.error} /> : null}
      {unhandledFailed ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted px-3 py-2 text-xs text-muted-foreground">
          <span>This automation run failed.</span>
          <Button
            type="button"
            size="xs"
            variant="outline"
            disabled={dismiss.isPending}
            onClick={() => dismiss.mutate(unhandledFailed.runId)}
          >
            Mark handled
          </Button>
        </div>
      ) : hasHandledFailure ? (
        <div className="flex items-center justify-between gap-2 px-1 text-xs text-muted-foreground">
          <span>Handled</span>
        </div>
      ) : null}
    </>
  );
}
