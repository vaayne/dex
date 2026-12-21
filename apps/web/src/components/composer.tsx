import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ArrowUp, ChevronDown, FileText, Plus, SlidersHorizontal, X } from "lucide-react";
import { formatSize, type Attachments, type DraftFile } from "../lib/attachments";
import { useNativeBackOverlay } from "../lib/native-host";
import { Spinner } from "./feedback";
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

// The file chip from upstream PromptBar.tsx, with a thumbnail, the upload state and the error.
function FileChip({ file, onRemove }: { file: DraftFile; onRemove: () => void }) {
  const uploading = !file.upload && !file.error;

  return (
    <li
      className={cn(
        "flex h-10 max-w-full min-w-0 dex-anim-pop items-center gap-2 rounded-lg py-1 pr-1 pl-1 text-xs pointer-coarse:h-auto",
        file.error ? "bg-red-tint" : "bg-card",
      )}
    >
      {file.preview ? (
        <img src={file.preview} alt="" className="size-8 shrink-0 rounded-md object-cover" />
      ) : (
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
          <FileText className="size-4" />
        </span>
      )}
      <span className="flex min-w-0 flex-col leading-tight">
        <span className="max-w-40 truncate font-medium text-foreground" title={file.name}>
          {file.name}
        </span>
        {file.error ? (
          <span role="alert" className="max-w-40 truncate text-red" title={file.error}>
            {file.error}
          </span>
        ) : (
          <span className="text-muted-foreground tabular-nums">
            {uploading ? "Uploading…" : formatSize(file.size)}
          </span>
        )}
      </span>
      {uploading ? <Spinner /> : null}
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={`Remove ${file.name}`}
        onClick={onRemove}
        className="shrink-0 rounded-md text-muted-foreground hover:bg-border/70 hover:text-foreground max-sm:size-11 pointer-coarse:size-11"
      >
        <X className="size-3.5" />
      </Button>
    </li>
  );
}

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
  "w-[272px] origin-(--transform-origin) dex-anim-pop-sm rounded-lg bg-card p-1 shadow-raised outline-none";

const menuItem =
  "flex w-full items-start gap-2.5 rounded-md px-2 py-1.5 text-left text-foreground data-highlighted:bg-accent data-disabled:opacity-40";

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
  fix,
  files,
  running,
  queueOnly = false,
  stoppable,
  disabledReason,
  pending,
  onSend,
  onStop,
  text,
  onTextChange,
  placeholder,
  commands,
  autoFocus = false,
}: {
  /** Actions inside the composer card. */
  controls?: ReactNode;
  /** The action after the disabled reason, for example a model picker. */
  fix?: ReactNode;
  /** The attachments for this input. */
  files?: Attachments;
  running: boolean;
  queueOnly?: boolean;
  stoppable: boolean;
  disabledReason?: string;
  pending: boolean;
  /** The mode is steer only while the bot runs. */
  onSend: (text: string, mode: SendMode) => Promise<void>;
  onStop: () => void;
  text: string;
  onTextChange: (text: string) => void;
  placeholder: string;
  /** Slash commands that Dex runs locally. */
  commands?: SlashCommand[];
  autoFocus?: boolean;
}) {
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
  const [active, setActive] = useState(0);
  const [dismissed, setDismissed] = useState(false);
  const command = commands ? parseCommand(text) : undefined;

  const menuCommands: SlashChoice[] = commands ?? [];

  const exact = command && findCommand(menuCommands, command.name);
  const options = command?.typingName && !dismissed ? matchCommands(menuCommands, command.name) : [];
  const highlighted = options[Math.min(active, options.length - 1)];
  const shownHint = hint?.for === text ? hint.text : undefined;

  const canAttach = !!files && !disabledReason;
  const expandedSettings = !!controls && expanded;

  const blocked = files?.uploading
    ? "Wait until the files upload"
    : files?.failed
      ? "Remove the files that failed"
      : "";

  const canSend = (!!text.trim() || !!files?.ready.length) && !blocked && !disabledReason && !pending;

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

  useEffect(() => {
    if (autoFocus) area.current?.focus();
  }, [autoFocus]);

  useLayoutEffect(() => {
    const element = area.current;

    if (!element) return;

    element.style.height = "auto";

    if (text) element.style.height = `${Math.min(element.scrollHeight, 200)}px`;
  }, [text]);

  function complete(picked: SlashChoice) {
    onTextChange(`/${picked.name} `);
    setActive(0);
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

  async function send(completes = true, modeOverride?: SendMode) {
    if (completes && !exact && highlighted) return complete(highlighted);

    if (command) {
      if (!pending) await runCommand(command.name, command.arg);

      return;
    }

    if (canSend) await onSend(text.trim(), modeOverride ?? sendMode);
  }

  return (
    <div className="@container/composer relative w-full">
      <SlashMenu
        id={menuId}
        options={options}
        active={Math.min(active, options.length - 1)}
        onPick={complete}
      />
      <form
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
          "relative isolate grid grid-cols-[auto_minmax(0,1fr)_auto] items-end gap-x-1 gap-y-1 overflow-hidden rounded-2xl border border-border bg-card px-1.5 py-1.5 transition-[border-color,box-shadow] duration-150 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30 @max-[21rem]/composer:pointer-coarse:px-1.5",
          controls &&
            (expandedSettings
              ? "grid-cols-[auto_auto_minmax(0,1fr)_auto]"
              : "grid-cols-[auto_minmax(0,1fr)_auto_auto]"),
          "@lg/composer:grid-cols-[auto_minmax(0,1fr)_auto] @lg/composer:gap-x-2 @lg/composer:gap-y-2.5 @lg/composer:bg-sidebar @lg/composer:p-3 dark:@lg/composer:bg-background",
          dropping && "border-primary focus-within:border-primary",
        )}
      >
        {files?.files.length ? (
          // Three rows at most; more files scroll, so the composer stays usable on a phone.
          <ul
            aria-label="Attached files"
            className="order-1 col-span-full -m-1 flex max-h-36 flex-wrap gap-1.5 overflow-y-auto overscroll-contain p-1"
          >
            {files.files.map((file) => (
              <FileChip key={file.key} file={file} onRemove={() => files.remove(file.key)} />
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
            "dex-touch:text-dex-body dex-touch:placeholder:truncate field-sizing-fixed max-h-[min(200px,35dvh)] min-h-[44px] w-full min-w-0 resize-none rounded-none border-0 bg-transparent px-1 py-2.5 text-sm leading-6 text-foreground shadow-none outline-none [overflow-wrap:anywhere] dark:bg-transparent placeholder:text-muted-foreground focus-visible:border-0 focus-visible:ring-0 disabled:cursor-not-allowed pointer-coarse:text-base @lg/composer:order-2 @lg/composer:col-span-full @lg/composer:min-h-[48px] @lg/composer:px-0.5 @lg/composer:py-0 @lg/composer:leading-5",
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
          onChange={(e) => {
            setDismissed(false);
            setActive(0);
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
            if (options.length && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
              e.preventDefault();
              const step = e.key === "ArrowDown" ? 1 : options.length - 1;
              setActive((Math.min(active, options.length - 1) + step) % options.length);

              return;
            }

            if (options.length && e.key === "Escape") {
              e.preventDefault();
              setDismissed(true);

              return;
            }

            if (highlighted && e.key === "Tab" && !e.shiftKey) {
              e.preventDefault();
              complete(highlighted);

              return;
            }

            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing &&
              !composing.current &&
              e.nativeEvent.keyCode !== 229
            ) {
              e.preventDefault();

              const nextMode = resolveEnterSendMode(sendMode, {
                running,
                queueOnly,
                alternate: e.metaKey || e.ctrlKey,
              });

              void send(true, nextMode).catch(() => {});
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
                "col-start-1 self-end shrink-0 rounded-xl text-muted-foreground hover:bg-accent hover:text-foreground max-sm:size-11 pointer-coarse:size-11 @lg/composer:order-3 @lg/composer:-ml-1.5 @lg/composer:size-8 @lg/composer:self-center @lg/composer:rounded-lg",
                expandedSettings ? "order-3" : "order-2",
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
                files.add([...(e.target.files ?? [])]);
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
                    "order-4 self-end shrink-0 rounded-xl text-muted-foreground aria-expanded:bg-accent max-sm:size-11 pointer-coarse:size-11 @lg/composer:hidden",
                    expandedSettings ? "col-start-2" : "col-start-3",
                  )}
                >
                  <SlidersHorizontal className="size-4" />
                </Button>
              }
            />
            <CollapsibleContent
              keepMounted
              ref={settingsRegion}
              className={cn(
                "dex-composer-controls min-w-0 min-h-11 flex-wrap items-center gap-1 @lg/composer:order-3 @lg/composer:col-start-2 @lg/composer:flex @lg/composer:min-h-8 @lg/composer:self-center",
                expandedSettings ? "order-5 col-start-3 flex" : "hidden",
              )}
            >
              {controls}
            </CollapsibleContent>
          </Collapsible>
        ) : null}
        <div
          className={cn(
            "flex items-center gap-1 self-end @lg/composer:order-3 @lg/composer:col-start-3 @lg/composer:self-center",
            expandedSettings ? "order-6" : "order-5",
            controls ? "col-start-4" : "col-start-3",
          )}
        >
          {stoppable && !hasDraft ? (
            <Button
              type="button"
              variant="default"
              size="icon-sm"
              aria-label="Stop run"
              title="Stop this run and its background work"
              // A missing model blocks new messages, not stopping the current run.
              disabled={pending}
              onClick={onStop}
              className="shrink-0 bg-foreground text-card hover:bg-foreground max-sm:size-11 pointer-coarse:size-11"
            >
              <span aria-hidden className="size-2.5 rounded-xs bg-current" />
            </Button>
          ) : hasRunMenu ? (
            // While anything can be stopped, a draft gets a split button: the main part sends,
            // the menu picks the mode and keeps Stop in reach even when sending is blocked.
            <div
              className={cn(
                "flex h-8 shrink-0 items-stretch overflow-hidden rounded-4xl transition-colors duration-150 max-sm:h-11 pointer-coarse:h-11",
                canSend ? "bg-primary text-primary-foreground" : "bg-muted text-muted-foreground",
              )}
            >
              <button
                type="submit"
                aria-label={sendLabel}
                title={splitTitle}
                disabled={!canSend}
                className="flex items-center justify-center px-2.5 text-xs font-medium whitespace-nowrap transition-colors hover:bg-primary-foreground/10 disabled:opacity-55 min-w-11 max-sm:min-h-11 pointer-coarse:min-h-11 @max-[21rem]/composer:px-1"
              >
                {splitLabel}
              </button>
              <DropdownMenu open={runMenuOpen} onOpenChange={setRunMenuOpen}>
                <DropdownMenuTrigger
                  aria-label={running && !queueOnly ? "Choose when to send" : "More run actions"}
                  className={cn(
                    "flex w-6 items-center justify-center border-l transition-colors max-sm:min-h-11 max-sm:w-11 pointer-coarse:min-h-11 pointer-coarse:w-11",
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
              aria-label={command ? "Run command" : sendLabel}
              title={command ? "Run command (Enter)" : blocked || sendLabel}
              disabled={command ? pending : !canSend}
              className={cn(
                "shrink-0 rounded-xl transition-[background-color,border-color,color,box-shadow,translate] duration-200 max-sm:size-11 pointer-coarse:size-11 @lg/composer:h-8 @lg/composer:w-auto @lg/composer:rounded-lg @lg/composer:px-3",
                // A disabled button is gray, so the accent color always means "you can send".
                canSend || command
                  ? "bg-primary text-primary-foreground hover:bg-primary/95 dark:hover:bg-primary/85"
                  : "bg-muted text-muted-foreground disabled:opacity-100",
              )}
            >
              <ArrowUp className="size-4 @lg/composer:hidden" />
              <span className="hidden text-xs font-medium @lg/composer:inline">Send</span>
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
