import type { Attachment, Bot, MessageInput } from "../api/generated/types.gen";
import { X } from "lucide-react";
import type { DraftFile, Uploads } from "./attachments";
import { useBotId } from "./bot-scope";
import {
  createContext,
  useEffect,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
  type Dispatch,
  type SetStateAction,
  type ReactNode,
} from "react";

export type InstructionDraft = Partial<Pick<Bot, "instructions" | "mainInstructions" | "workInstructions">>;

const instructionKeys = ["instructions", "mainInstructions", "workInstructions"] as const;

export function instructionChanges(draft: InstructionDraft | null, saved: InstructionDraft | undefined) {
  const changes: InstructionDraft = {};

  for (const key of instructionKeys) {
    const value = draft?.[key];

    if (value !== undefined && value !== (saved?.[key] ?? "")) changes[key] = value;
  }

  return changes;
}

type Notice = { id: number; text: string };

type ComposerDraft = { text: string; files: DraftFile[]; literal?: boolean };

const emptyComposer: ComposerDraft = { text: "", files: [] };

/** Main keeps its original Bot key. A Session draft is isolated by Bot and Session ID. */
export function composerKey(botId: string, sessionId?: number) {
  return sessionId === undefined ? botId : `${botId}\u0000${sessionId}`;
}

export type ComposerRetry = {
  body: MessageInput;
  attachments: Attachment[];
  // Each send attempt owns its cleanup, including retries that keep body.id.
  attempt: string;
};

export type ComposerRetryHandle = {
  get: () => ComposerRetry | undefined;
  set: (value: ComposerRetry | undefined) => void;
  clear: (attempt: string) => void;
};

export type ComposerDraftHandle = {
  key: string;
  text: string;
  literal: boolean;
  setLiteralText: (value: SetStateAction<string>, expected?: string) => void;
  files: DraftFile[];
  setText: Dispatch<SetStateAction<string>>;
  setFiles: Dispatch<SetStateAction<DraftFile[]>>;
  uploads: { current: Uploads };
  retry: ComposerRetryHandle;
};

function resolveText(value: SetStateAction<string>, current: string) {
  // React state setters accept a value or an updater.
  // eslint-disable-next-line anti-slop/no-runtime-typeof
  return typeof value === "function" ? value(current) : value;
}

function resolveFiles(value: SetStateAction<DraftFile[]>, current: DraftFile[]) {
  // React state setters accept a value or an updater.
  // eslint-disable-next-line anti-slop/no-runtime-typeof
  return typeof value === "function" ? value(current) : value;
}

type AppState = {
  composers: Record<string, ComposerDraft>;
  setComposer: (key: string, change: (draft: ComposerDraft) => ComposerDraft) => void;
  composerUploads: { current: Uploads };
  getComposerRetry: (key: string) => ComposerRetry | undefined;
  setComposerRetry: (key: string, value: ComposerRetry | undefined) => void;
  clearComposerRetry: (key: string, attempt: string) => void;

  // The unsaved instructions. It lives above the routes, so it survives navigation.
  drafts: Record<string, InstructionDraft | null>;
  setDraft: (botId: string, draft: InstructionDraft | null) => void;
  // Clears the draft after a save of `saved`, unless the draft changed since. Returns true when
  // the draft is kept. It reads the current draft, so a callback from an old page is safe.
  settleDraft: (botId: string, saved: InstructionDraft) => boolean;
  notify: (text: string) => void;
};

const AppContext = createContext<AppState | null>(null);

/** The unsaved instruction drafts of every Bot, when an AppProvider is mounted. */
export function useInstructionDrafts() {
  const state = useContext(AppContext);

  return state?.drafts ?? emptyDrafts;
}

const emptyDrafts: Record<string, InstructionDraft | null> = {};

export function usePromptDraft() {
  const state = useContext(AppContext);

  if (!state) throw new Error("usePromptDraft needs an AppProvider.");

  return (botId: string, sessionId: number | undefined, text: string) =>
    state.setComposer(composerKey(botId, sessionId), (current) => ({
      ...current,
      text: current.text.trim() ? `${current.text}\n\n${text}` : text,
      literal: true,
    }));
}

export function useComposerDraft(sessionId?: number): ComposerDraftHandle {
  const state = useContext(AppContext);

  if (!state) throw new Error("useComposerDraft needs an AppProvider.");

  const botId = useBotId();
  const key = composerKey(botId, sessionId);
  const draft = state.composers[key] ?? emptyComposer;

  const setText: Dispatch<SetStateAction<string>> = (value) =>
    state.setComposer(key, (current) => {
      const text = resolveText(value, current.text);

      return { ...current, text, literal: current.literal && text !== "" };
    });

  const setFiles: Dispatch<SetStateAction<DraftFile[]>> = (value) =>
    state.setComposer(key, (current) => ({ ...current, files: resolveFiles(value, current.files) }));

  return {
    key,
    text: draft.text,
    literal: !!draft.literal,
    setLiteralText: (value, expected) =>
      state.setComposer(key, (current) =>
        expected === undefined || current.text === expected
          ? { ...current, text: resolveText(value, current.text), literal: true }
          : current,
      ),
    files: draft.files,
    setText,
    setFiles,
    uploads: state.composerUploads,
    retry: {
      get: () => state.getComposerRetry(key),
      set: (value) => state.setComposerRetry(key, value),
      clear: (attempt) => state.clearComposerRetry(key, attempt),
    },
  };
}

export function useApp() {
  const state = useContext(AppContext);

  if (!state) throw new Error("useApp needs an AppProvider.");

  const botId = useBotId();
  const key = composerKey(botId);

  const setComposerText: Dispatch<SetStateAction<string>> = (value) =>
    state.setComposer(key, (draft) => ({ ...draft, text: resolveText(value, draft.text) }));

  const setComposerFiles: Dispatch<SetStateAction<DraftFile[]>> = (value) =>
    state.setComposer(key, (draft) => ({ ...draft, files: resolveFiles(value, draft.files) }));

  return {
    ...state,
    composer: state.composers[key] ?? emptyComposer,
    setComposerText,
    setComposerFiles,
    draft: state.drafts[botId] ?? null,
    setDraft: (value: InstructionDraft | null) => state.setDraft(botId, value),
    settleDraft: (saved: InstructionDraft) => state.settleDraft(botId, saved),
  };
}

export function AppProvider({ children }: { children: ReactNode }) {
  const [composers, setComposers] = useState<Record<string, ComposerDraft>>({});
  const composerUploads = useRef<Uploads>(new Map());
  const composerRetries = useRef<Record<string, ComposerRetry | undefined>>({});

  const setComposer = useCallback((key: string, change: (draft: ComposerDraft) => ComposerDraft) => {
    setComposers((previous) => ({ ...previous, [key]: change(previous[key] ?? emptyComposer) }));
  }, []);

  const getComposerRetry = useCallback((key: string) => composerRetries.current[key], []);

  const setComposerRetry = useCallback((key: string, value: ComposerRetry | undefined) => {
    if (value) composerRetries.current[key] = value;
    else delete composerRetries.current[key];
  }, []);

  const clearComposerRetry = useCallback((key: string, attempt: string) => {
    if (composerRetries.current[key]?.attempt === attempt) delete composerRetries.current[key];
  }, []);

  useEffect(() => {
    const uploads = composerUploads.current;

    return () => {
      for (const upload of uploads.values()) {
        upload.abort.abort();

        if (upload.preview) URL.revokeObjectURL(upload.preview);
      }
    };
  }, []);

  const [drafts, setDraftState] = useState<Record<string, InstructionDraft | null>>({});
  const current = useRef<Record<string, InstructionDraft | null>>({});
  const [notices, setNotices] = useState<Notice[]>([]);
  const next = useRef(0);

  const setDraft = useCallback((botId: string, value: InstructionDraft | null) => {
    current.current = { ...current.current, [botId]: value };
    setDraftState(current.current);
  }, []);

  const settleDraft = useCallback(
    (botId: string, saved: InstructionDraft) => {
      const remaining = { ...current.current[botId] };

      for (const key of instructionKeys) {
        if (remaining[key] === saved[key]) delete remaining[key];
      }

      const kept = Object.keys(remaining).length > 0;
      setDraft(botId, kept ? remaining : null);

      return kept;
    },
    [setDraft],
  );

  const dismiss = useCallback((id: number) => setNotices((all) => all.filter((n) => n.id !== id)), []);

  const notify = useCallback(
    (text: string) => {
      const id = ++next.current;
      setNotices((all) => [...all.slice(-2), { id, text }]);
      setTimeout(() => dismiss(id), 6000);
    },
    [dismiss],
  );

  const state = useMemo(
    () => ({
      composers,
      setComposer,
      composerUploads,
      getComposerRetry,
      setComposerRetry,
      clearComposerRetry,
      drafts,
      setDraft,
      settleDraft,
      notify,
    }),
    [
      composers,
      setComposer,
      getComposerRetry,
      setComposerRetry,
      clearComposerRetry,
      drafts,
      setDraft,
      settleDraft,
      notify,
    ],
  );

  return (
    <AppContext.Provider value={state}>
      {children}
      {/* The live region stays mounted, so screen readers announce each new notice. */}
      <div
        role="status"
        aria-live="polite"
        className="pointer-events-none fixed inset-x-0 bottom-4 z-[60] flex flex-col items-center gap-2 px-4"
      >
        {notices.map((notice) => (
          <div
            key={notice.id}
            className="pointer-events-auto flex max-w-[440px] dex-anim-fade-up items-center gap-2 rounded-full bg-card py-1.5 pr-1.5 pl-4 text-xs font-medium text-foreground shadow-raised"
          >
            <span>{notice.text}</span>
            <button
              type="button"
              aria-label="Dismiss notification"
              onClick={() => dismiss(notice.id)}
              className="flex size-6 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
            >
              <X size={14} />
            </button>
          </div>
        ))}
      </div>
    </AppContext.Provider>
  );
}
