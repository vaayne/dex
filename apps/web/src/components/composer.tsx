import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { listPromptsOptions } from "../api/generated/@tanstack/react-query.gen";
import { getPrompt } from "../api/generated/sdk.gen";
import { ArrowUp, ChevronDown, Plus, SlidersHorizontal } from "lucide-react";
import { type Attachments } from "../lib/attachments";
import { hasOpenOverlay, isComposing, isEditable, isPlainKey } from "../lib/keyboard";
import {
  allowsAutoFocus,
  canClaimChatVisitFocus,
  claimChatVisitFocus,
  consumeChatVisitFocus,
  currentChatVisit,
} from "../lib/input-focus";
import { useShortViewport } from "../lib/visual-viewport";
import { useNativeBackOverlay } from "../lib/native-host";
import { DraftAttachment } from "./message-attachments";
import { Button } from "./ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./ui/collapsible";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";
import { Textarea } from "./ui/textarea";
import {
  findCommand,
  matchCommands,
  parseCommand,
  SlashMenu,
  type SlashChoice,
  type SlashCommand,
} from "./slash-commands";
import { cn } from "../lib/utils";

/** What a message does while the bot runs: join the run after the current tool step, or wait. */
export type SendMode = "steer" | "followUp";

/** Resolve the mode used when sending with Enter or Cmd/Ctrl+Enter. */
export function resolveEnterSendMode(
  sendMode: SendMode,
  { running, queueOnly, alternate }: { running: boolean; queueOnly: boolean; alternate: boolean },
): SendMode {
  if (!running || queueOnly) return "followUp";

  return alternate ? (sendMode === "steer" ? "followUp" : "steer") : sendMode;
}

const menuPopup =
  "w-[272px] origin-(--transform-origin) dex-anim-pop-sm rounded-dex-group bg-card p-1 shadow-raised outline-none";

const menuItem =
  "flex w-full items-start gap-2.5 rounded-dex-row px-2 py-1.5 text-left text-foreground data-highlighted:bg-accent data-disabled:opacity-40";

function MenuText({ title, help, shortcut }: { title: string; help: string; shortcut?: string }) {
  return (
    <span className="flex min-w-0 flex-1 flex-col">
      <span className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium">{title}</span>
        {shortcut ? <kbd className="font-mono text-xs text-muted-foreground">{shortcut}</kbd> : null}
      </span>
      <span className="text-xs text-muted-foreground">{help}</span>
    </span>
  );
}

// Look from upstream IceCreamHarness.tsx: a floating card with a model button and round actions.
export function Composer({
  controls,
  contextControl,
  fix,
  files,
  running,
  queueOnly = false,
  stoppable,
  disabledReason,
  sendPaused,
  pending,
  onSend,
  onStop,
  text,
  onTextChange,
  literal,
  onExpandPrompt,
  placeholder,
  commands,
  visible,
  focusRequest = 0,
}: {
  /** Actions inside the composer card. */
  controls?: ReactNode;
  /** Context usage control placed beside the primary send/stop action. */
  contextControl?: ReactNode;
  /** The action after the disabled reason, for example a model picker. */
  fix?: ReactNode;
  /** The attachments for this input. */
  files?: Attachments;
  running: boolean;
  queueOnly?: boolean;
  stoppable: boolean;
  disabledReason?: string;
  sendPaused: boolean;
  pending: boolean;
  /** The mode is steer only while the bot runs. */
  onSend: (text: string, mode: SendMode) => Promise<void>;
  onStop: () => void;
  text: string;
  onTextChange: (text: string) => void;
  literal?: boolean;
  onExpandPrompt?: (text: string, expected: string) => void;
  placeholder: string;
  /** Slash commands that Dex runs locally. */
  commands?: SlashCommand[];
  visible: boolean;
  /** Monotonic counter for explicit desktop composer-reveal focus requests. */
  focusRequest?: number;
}) {
  const shortViewport = useShortViewport();
  const area = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const descriptionId = useId();
  const menuId = useId();
  const settingsToggle = useRef<HTMLButtonElement>(null);
  const settingsRegion = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [dropping, setDropping] = useState(false);
  // The send button keeps the chosen mode until the run ends.
  const [mode, setMode] = useState<SendMode>("steer");
  const [wasRunning, setWasRunning] = useState(running);

  if (running !== wasRunning) {
    setWasRunning(running);

    if (!running) setMode("steer");
  }

  // The hint stays until the draft changes.
  const [hint, setHint] = useState<{ text: string; for: string }>();
  const [selected, setSelected] = useState<string>();
  const [dismissed, setDismissed] = useState(false);
  const command = commands && !literal ? parseCommand(text) : undefined;
  const expansion = useRef<AbortController | null>(null);
  const { data: library } = useQuery({ ...listPromptsOptions(), enabled: visible && !!onExpandPrompt });

  useLayoutEffect(() => {
    if (!visible || literal || !text) return;

    return () => {
      expansion.current?.abort();
      expansion.current = null;
    };
  }, [text, visible, literal]);

  const menuCommands: SlashChoice[] = [
    ...(commands ?? []),
    ...(library?.prompts ?? []).map(({ id, name }) => ({
      name,
      promptId: id,
      args: "",
      help: "Insert saved Prompt",
    })),
  ];

  const exact = command && findCommand(menuCommands, command.name);

  const options =
    visible && command?.typingName && !dismissed ? matchCommands(menuCommands, command.name) : [];

  const selectedIndex = options.findIndex(({ name }) => name === selected);
  const active = Math.max(0, selectedIndex);
  const highlighted = options[active];
  const shownHint = hint?.for === text ? hint.text : undefined;

  const writesBlocked = sendPaused || !!disabledReason;
  const canAttach = !!files && !writesBlocked;
  const expandedSettings = !!controls && expanded;

  const blocked = files?.uploading
    ? "Wait until the files upload"
    : files?.failed
      ? "Remove the files that failed"
      : "";

  const canSend = (!!text.trim() || !!files?.ready.length) && !blocked && !writesBlocked && !pending;

  const hasDraft = !!text.trim() || !!files?.files.length;
  const hasRunMenu = stoppable && hasDraft && !command;
  const [runMenuOpen, setRunMenuOpen] = useState(false);

  if (!hasRunMenu && runMenuOpen) setRunMenuOpen(false);

  useNativeBackOverlay(hasRunMenu && runMenuOpen, () => setRunMenuOpen(false));
  const sendMode: SendMode = running && !queueOnly ? mode : "followUp";
  const sendLabel = !running ? "Send message" : sendMode === "steer" ? "Steer this run" : "Queue message";
  const splitLabel = !running ? "Send" : sendMode === "steer" ? "Steer" : "Queue";

  const splitTitle =
    blocked ||
    (running && !queueOnly
      ? `${sendLabel} (Enter · ⌘↵ to ${sendMode === "steer" ? "queue" : "steer"})`
      : `${sendLabel} (Enter)`);

  const inputLabel = running ? (queueOnly ? "Queue a message…" : "Add to this run…") : placeholder;

  // Focus once per chat visit on non-touch inputs. Any user interaction during loading,
  // an open overlay, or an already focused editable control cancels automatic focus.
  useEffect(() => {
    if (!visible) return;

    const targetVisit = currentChatVisit();

    if (!allowsAutoFocus()) {
      consumeChatVisitFocus(targetVisit);

      return;
    }

    if (disabledReason || !canClaimChatVisitFocus(targetVisit)) return;

    const frame = requestAnimationFrame(() => {
      if (hasOpenOverlay() || isEditable(document.activeElement)) return;

      if (claimChatVisitFocus(targetVisit)) area.current?.focus({ preventScroll: true });
    });

    return () => cancelAnimationFrame(frame);
  }, [visible, disabledReason]);

  // Independent one-shot focus request when the user explicitly reveals the composer from a question card.
  const lastFocusRequest = useRef(0);
  useEffect(() => {
    if (!visible || !focusRequest || focusRequest === lastFocusRequest.current) return;

    if (!allowsAutoFocus()) {
      lastFocusRequest.current = focusRequest;

      return;
    }

    if (disabledReason) return;

    let cancelled = false;

    const cancel = () => {
      cancelled = true;
    };

    document.addEventListener("pointerdown", cancel, { capture: true, passive: true });
    document.addEventListener("keydown", cancel, { capture: true, passive: true });

    const frame = requestAnimationFrame(() => {
      document.removeEventListener("pointerdown", cancel, { capture: true });
      document.removeEventListener("keydown", cancel, { capture: true });
      lastFocusRequest.current = focusRequest;

      if (cancelled || !allowsAutoFocus() || hasOpenOverlay() || isEditable(document.activeElement)) return;

      area.current?.focus({ preventScroll: true });
    });

    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("pointerdown", cancel, { capture: true });
      document.removeEventListener("keydown", cancel, { capture: true });
    };
  }, [visible, focusRequest, disabledReason]);

  // Collapse expanded session settings if the viewport becomes short while typing so textarea + Send/Stop stay in one row.
  useEffect(() => {
    if (shortViewport && expanded && document.activeElement === area.current) setExpanded(false);
  }, [shortViewport, expanded]);

  useLayoutEffect(() => {
    const element = area.current;

    if (!element) return;

    element.style.height = "auto";

    if (text) element.style.height = `${Math.min(element.scrollHeight, 200)}px`;
  }, [text]);

  async function insertPrompt(picked: SlashChoice) {
    if (!picked.promptId || !onExpandPrompt || pending || expansion.current) return;

    const request = new AbortController();
    expansion.current = request;

    try {
      const { data } = await getPrompt({
        path: { promptId: picked.promptId },
        cache: "no-store",
        signal: request.signal,
        throwOnError: true,
      });

      if (request.signal.aborted) return;

      if (data.name !== picked.name) throw new Error("Prompt renamed");

      onExpandPrompt(data.body + (command?.suffix ?? ""), text);
      setSelected(undefined);
      area.current?.focus();
    } catch {
      if (!request.signal.aborted) {
        setHint({
          for: text,
          text: `Could not insert /${picked.name}. Select a current Prompt and try again.`,
        });
      }
    } finally {
      if (expansion.current === request) expansion.current = null;
    }
  }

  function complete(picked: SlashChoice) {
    if (picked.promptId) {
      void insertPrompt(picked);

      return;
    }

    onTextChange(`/${picked.name} `);
    setSelected(undefined);
    area.current?.focus();
  }

  async function runCommand(name: string, arg: string) {
    const found = findCommand(commands ?? [], name);

    if (!found) {
      setHint({
        for: text,
        text: `Unknown command /${name}. Type / to see the commands. To send text that starts with /, put a space before it.`,
      });

      return;
    }

    if (found.unavailable) {
      setHint({ for: text, text: `/${found.name}: ${found.unavailable}` });

      return;
    }

    if (await found.run(arg)) onTextChange("");
  }

  function setSettingsOpen(next: boolean) {
    setExpanded(next);

    // Collapsing hides whatever had focus inside the settings; keep it on the toggle.
    if (!next && settingsRegion.current?.contains(document.activeElement)) {
      settingsToggle.current?.focus({ preventScroll: true });
    }
  }

  async function send(modeOverride?: SendMode, fromKeyboard = false) {
    if (writesBlocked || expansion.current) return;

    if (fromKeyboard && selected && !dismissed && command?.typingName) {
      if (selectedIndex >= 0 && highlighted) return complete(highlighted);

      setSelected(undefined);
      setHint({ for: text, text: "The selected command is no longer available." });

      return;
    }

    if (highlighted && !exact) return complete(highlighted);

    if (command) {
      if (exact?.promptId) await insertPrompt(exact);
      else if (!pending) await runCommand(command.name, command.arg);

      return;
    }

    if (canSend) await onSend(text.trim(), modeOverride ?? sendMode);
  }

  return (
    <div
      data-composer-root=""
      className="@container/composer relative w-full"
      onBlur={(e) => {
        if (!options.length || e.relatedTarget === area.current) return;

        // The textarea and its options share focus until the user leaves both.
        if (e.relatedTarget?.closest('[role="listbox"]')?.id === menuId) return;

        setDismissed(true);
      }}
    >
      <SlashMenu id={menuId} options={options} active={active} onPick={complete} />
      <form
        data-composer-form=""
        onSubmit={(e) => {
          if (e.target !== e.currentTarget) return;

          e.preventDefault();
          void send().catch(() => {});
        }}
        onDragOver={(e) => {
          if (!canAttach || !e.dataTransfer.types.includes("Files")) return;
          e.preventDefault();
          setDropping(true);
        }}
        onDragLeave={(e) => {
          if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget)))
            setDropping(false);
        }}
        onDrop={(e) => {
          setDropping(false);

          if (!canAttach || !e.dataTransfer.files.length) return;
          e.preventDefault();
          files.add([...e.dataTransfer.files]);
        }}
        className={cn(
          "relative isolate grid max-h-[max(3.5rem,calc(var(--dex-app-height)-7rem))] grid-cols-[auto_minmax(0,1fr)_auto] items-end gap-x-1 gap-y-1 overflow-y-auto overscroll-contain rounded-dex-group border border-border bg-popover shadow-composer px-1.5 py-1.5 transition-[border-color,box-shadow] duration-150 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30 @max-[21rem]/composer:pointer-coarse:px-1.5",
          controls &&
            (expandedSettings
              ? "grid-cols-[auto_auto_minmax(0,1fr)_auto] items-center"
              : "grid-cols-[auto_minmax(0,1fr)_auto_auto]"),
          !shortViewport &&
            "@lg/composer:grid-cols-[auto_minmax(0,1fr)_auto] @lg/composer:gap-x-2 @lg/composer:gap-y-2.5 @lg/composer:border-input @lg/composer:p-3",
          dropping && "border-primary focus-within:border-primary",
        )}
      >
        {files?.files.length ? (
          // Three rows at most; more files scroll, so the composer stays usable on a phone.
          <ul
            aria-label="Attached files"
            className="order-1 col-span-full -m-1 flex max-h-[min(9rem,calc(var(--dex-app-height)*0.2))] flex-wrap gap-1.5 overflow-y-auto overscroll-contain p-1"
          >
            {files.files.map((file) => (
              <DraftAttachment key={file.key} file={file} onRemove={() => files.remove(file.key)} />
            ))}
          </ul>
        ) : null}
        {shownHint ? (
          <p role="status" className="order-1 col-span-full px-1 text-xs text-muted-foreground">
            {shownHint}
          </p>
        ) : null}
        {files?.notice ? (
          <p role="alert" className="order-1 col-span-full px-1 text-xs text-red">
            {files.notice}
          </p>
        ) : null}
        {/* WebKit can zoom when a touch user focuses an input with text smaller than 16px. */}
        <Textarea
          ref={area}
          rows={1}
          className={cn(
            "dex-composer-textarea dex-touch:text-dex-body dex-touch:placeholder:truncate field-sizing-fixed max-h-[min(200px,calc(var(--dex-app-height)*0.28))] min-h-[44px] w-full min-w-0 resize-none rounded-none border-0 bg-transparent px-1 py-2.5 text-sm leading-6 text-foreground shadow-none outline-none [overflow-wrap:anywhere] dark:bg-transparent placeholder:text-muted-foreground focus-visible:border-0 focus-visible:ring-0 disabled:cursor-not-allowed pointer-coarse:text-base",
            !shortViewport &&
              "@lg/composer:order-2 @lg/composer:col-span-full @lg/composer:min-h-[48px] @lg/composer:px-0.5 @lg/composer:py-0 @lg/composer:leading-5",
            expandedSettings ? "order-2 col-span-full" : "order-3 col-start-2",
          )}
          maxLength={32000}
          placeholder={inputLabel}
          aria-label={inputLabel}
          aria-describedby={descriptionId}
          aria-controls={options.length ? menuId : undefined}
          aria-activedescendant={highlighted ? `${menuId}-${highlighted.name}` : undefined}
          value={text}
          disabled={!!disabledReason}
          onFocus={() => {
            if (shortViewport && expanded) setExpanded(false);
          }}
          onChange={(e) => {
            expansion.current?.abort();
            expansion.current = null;
            setDismissed(false);
            setSelected(undefined);
            onTextChange(e.target.value);
          }}
          onPaste={(e) => {
            if (!canAttach) return;

            const pasted = [...e.clipboardData.items].flatMap((item) => {
              if (item.kind !== "file") return [];

              const file = item.getAsFile();

              return file ? [file] : [];
            });

            if (!pasted.length) return;
            e.preventDefault();
            files.add(pasted);
          }}
          onCompositionStart={() => {
            composing.current = true;
          }}
          onCompositionEnd={() => {
            composing.current = false;
          }}
          onKeyDown={(e) => {
            if (e.defaultPrevented) return;

            if (composing.current || isComposing(e.nativeEvent)) {
              // Keep Escape with the IME even when WebKit has cleared its event flag.
              if (e.key === "Escape") e.stopPropagation();

              return;
            }

            if (options.length && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
              e.preventDefault();
              const step = e.key === "ArrowDown" ? 1 : options.length - 1;
              setSelected(options[(active + step) % options.length]?.name);

              return;
            }

            if (options.length && e.key === "Escape" && isPlainKey(e.nativeEvent)) {
              e.preventDefault();
              setDismissed(true);

              return;
            }

            if (highlighted && e.key === "Tab" && !e.shiftKey) {
              e.preventDefault();
              complete(highlighted);

              return;
            }

            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();

              const nextMode = resolveEnterSendMode(sendMode, {
                running,
                queueOnly,
                alternate: e.metaKey || e.ctrlKey,
              });

              void send(nextMode, true).catch(() => {});
            }
          }}
        />
        {files ? (
          <>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label="Attach files"
              title="Attach files"
              disabled={!canAttach}
              onClick={() => picker.current?.click()}
              className={cn(
                "col-start-1 self-end shrink-0 rounded-dex-field text-muted-foreground hover:bg-accent hover:text-foreground max-lg:size-11 pointer-coarse:size-11",
                !shortViewport &&
                  "@lg/composer:order-3 @lg/composer:-ml-1.5 @lg/composer:size-8 @lg/composer:self-center",
                expandedSettings ? "order-4 self-center" : "order-2",
              )}
            >
              <Plus className="size-4" />
            </Button>
            <input
              ref={picker}
              type="file"
              multiple
              className="sr-only"
              tabIndex={-1}
              aria-hidden="true"
              onChange={(e) => {
                if (canAttach) files.add([...(e.target.files ?? [])]);
                // The same file can be picked again after a remove.
                e.target.value = "";
              }}
            />
          </>
        ) : null}
        {controls ? (
          <Collapsible open={expanded} onOpenChange={setSettingsOpen} className="contents">
            <CollapsibleTrigger
              render={
                <Button
                  ref={settingsToggle}
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Session settings"
                  title="Session settings"
                  className={cn(
                    "order-4 self-end shrink-0 rounded-dex-field text-muted-foreground aria-expanded:bg-accent max-lg:size-11 pointer-coarse:size-11",
                    !shortViewport && "@lg/composer:hidden",
                    expandedSettings ? "col-start-2 self-center" : "col-start-3",
                  )}
                >
                  <SlidersHorizontal className="size-4" />
                </Button>
              }
            />
            <CollapsibleContent
              keepMounted
              // Wide layouts show this region inline via CSS while collapsed; keeping the HTML
              // hidden attribute makes Base UI FloatingFocusManager skip returning focus to it.
              hidden={false}
              ref={settingsRegion}
              className={cn(
                "dex-composer-controls min-w-0 flex-nowrap items-center justify-start gap-1 overflow-hidden",
                !shortViewport &&
                  "@lg/composer:order-3 @lg/composer:col-start-2 @lg/composer:col-span-1 @lg/composer:flex @lg/composer:min-h-8 @lg/composer:self-center @lg/composer:border-t-0 @lg/composer:pt-0",
                expandedSettings
                  ? "order-3 col-span-full flex min-h-9 border-t border-border/50 pt-1 max-lg:min-h-11 pointer-coarse:min-h-11"
                  : "hidden",
              )}
            >
              {controls}
            </CollapsibleContent>
          </Collapsible>
        ) : null}
        <div
          className={cn(
            "flex items-center justify-end gap-1 self-end",
            !shortViewport && "@lg/composer:order-3 @lg/composer:col-start-3 @lg/composer:self-center",
            expandedSettings ? "order-5 self-center" : "order-5",
            controls ? "col-start-4" : "col-start-3",
          )}
        >
          {contextControl ? (
            <div
              className={cn(
                "shrink-0 items-center",
                expandedSettings ? "flex" : shortViewport ? "hidden" : "hidden @lg/composer:flex",
              )}
            >
              {contextControl}
            </div>
          ) : null}
          {stoppable && !hasDraft ? (
            <Button
              type="button"
              variant="default"
              size="icon-sm"
              aria-label="Stop run"
              data-stop-run=""
              title="Stop this run"
              // A missing model blocks new messages, not stopping the current run.
              disabled={pending}
              onClick={onStop}
              className="shrink-0 bg-foreground text-card hover:bg-foreground max-lg:size-11 pointer-coarse:size-11"
            >
              <span aria-hidden className="size-2.5 rounded-xs bg-current" />
            </Button>
          ) : hasRunMenu ? (
            // While anything can be stopped, a draft gets a split button: the main part sends,
            // the menu picks the mode and keeps Stop in reach even when sending is blocked.
            <div
              className={cn(
                "flex h-8 shrink-0 items-stretch overflow-hidden rounded-dex-field transition-colors duration-150 max-lg:h-11 pointer-coarse:h-11",
                canSend ? "dex-primary-surface text-primary-foreground" : "bg-muted text-muted-foreground",
              )}
            >
              <button
                type="submit"
                aria-label={sendLabel}
                title={splitTitle}
                disabled={!canSend}
                className="flex items-center justify-center px-2.5 text-xs font-medium whitespace-nowrap transition-colors hover:bg-primary-foreground/10 disabled:opacity-55 min-w-11 dex-touch-row @max-[21rem]/composer:px-1"
              >
                {splitLabel}
              </button>
              <DropdownMenu open={runMenuOpen} onOpenChange={setRunMenuOpen}>
                <DropdownMenuTrigger
                  aria-label={running && !queueOnly ? "Choose when to send" : "More run actions"}
                  className={cn(
                    "flex w-6 items-center justify-center border-l transition-colors dex-touch-row max-lg:w-11 pointer-coarse:w-11",
                    canSend
                      ? "border-primary-foreground/25 text-primary-foreground/90 hover:bg-primary-foreground/10 hover:text-primary-foreground"
                      : "border-border text-foreground hover:bg-accent",
                  )}
                >
                  <ChevronDown className="size-3.5" />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" side="top" sideOffset={6} className={menuPopup}>
                  {running && !queueOnly ? (
                    <>
                      <DropdownMenuRadioGroup
                        value={mode}
                        onValueChange={(value) => setMode(value === "followUp" ? "followUp" : "steer")}
                      >
                        <DropdownMenuRadioItem value="steer" className={cn(menuItem, "pr-8")}>
                          <MenuText
                            title="Steer"
                            help="Joins this run after the current tool step"
                            shortcut={mode === "steer" ? "Enter" : "⌘↵"}
                          />
                        </DropdownMenuRadioItem>
                        <DropdownMenuRadioItem value="followUp" className={cn(menuItem, "pr-8")}>
                          <MenuText
                            title="Queue"
                            help="Runs after this reply ends"
                            shortcut={mode === "followUp" ? "Enter" : "⌘↵"}
                          />
                        </DropdownMenuRadioItem>
                      </DropdownMenuRadioGroup>
                      <DropdownMenuSeparator className="mx-1.5 my-1 h-px bg-border" />
                    </>
                  ) : null}
                  <DropdownMenuItem
                    disabled={pending}
                    onClick={onStop}
                    className={cn(
                      menuItem,
                      "text-red data-highlighted:bg-red-tint data-highlighted:text-red",
                    )}
                  >
                    <span aria-hidden className="mt-1 ml-1 size-2.5 shrink-0 rounded-xs bg-current" />
                    <MenuText title="Stop" help="Stop this run. Your draft stays." />
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          ) : (
            <Button
              type="submit"
              variant="default"
              size="icon-sm"
              aria-label={exact?.promptId ? "Insert Prompt" : command ? "Run command" : sendLabel}
              title={
                exact?.promptId
                  ? "Insert Prompt (Enter)"
                  : command
                    ? "Run command (Enter)"
                    : blocked || sendLabel
              }
              disabled={command ? writesBlocked || pending : !canSend}
              className={cn(
                "shrink-0 transition-[background-color,border-color,color,box-shadow,translate] duration-200 max-lg:size-11 pointer-coarse:size-11",
                !shortViewport && "@lg/composer:h-8 @lg/composer:w-auto @lg/composer:px-3",
                // A disabled button is gray, so the accent color always means "you can send".
                !(canSend || command) && "bg-muted text-muted-foreground disabled:opacity-100",
              )}
            >
              <ArrowUp className={cn("size-4", !shortViewport && "@lg/composer:hidden")} />
              <span className={cn("hidden text-xs font-medium", !shortViewport && "@lg/composer:inline")}>
                Send
              </span>
            </Button>
          )}
        </div>
      </form>
      <p
        id={descriptionId}
        className={cn(
          "mt-2 px-2 text-center text-xs text-muted-foreground",
          !disabledReason && !fix && "sr-only",
        )}
      >
        {disabledReason}
        {fix ? <> {fix}</> : null}
      </p>
    </div>
  );
}
