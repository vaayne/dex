import { useMutation } from "@tanstack/react-query";
import { useRef, useState, type ReactNode } from "react";
import { putBotAvatarImage } from "../api/generated/sdk.gen";
import { getBotQueryKey, listBotsQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { saveBot } from "../lib/bot";
import { queryClient } from "../lib/queries";
import { cn } from "../lib/utils";
import { Failure } from "./feedback";
import { SegmentedControl } from "./segmented-control";
import { Button } from "./ui/button";
import {
  BloubCanvas,
  bloubForms,
  bloubPalette,
  BotAvatar,
  parseBloubAvatar,
  resolveBloubAvatar,
  type BloubColorId,
  type BloubFormId,
  type BotAvatarChoice,
} from "./bot-avatar";

// The limits of the control: internal/bot.AvatarMaxSize and AvatarImageType.
const maxAvatarSize = 5 << 20;
const avatarTypes = new Set(["image/png", "image/jpeg", "image/webp"]);

type AvatarMode = "plush" | "flat" | "upload";

type PreviewState = "idle" | "thinking";

const allModeOptions: readonly { id: AvatarMode; label: string }[] = [
  { id: "plush", label: "Plush" },
  { id: "flat", label: "Flat" },
  { id: "upload", label: "Upload" },
];

const bloubModeOptions: readonly { id: AvatarMode; label: string }[] = [
  { id: "plush", label: "Plush" },
  { id: "flat", label: "Flat" },
];

const previewStateOptions: readonly { id: PreviewState; label: string }[] = [
  { id: "idle", label: "Idle" },
  { id: "thinking", label: "Thinking" },
];

function titleCase(id: string): string {
  return id.charAt(0).toUpperCase() + id.slice(1);
}

function initialMode(entityId: string, entityName: string, value: string, allowUpload: boolean): AvatarMode {
  if (allowUpload && value === "upload") return "upload";

  return resolveBloubAvatar({ id: entityId, name: entityName, avatar: value }).style;
}

function avatarSummary(bot: BotAvatarChoice): string {
  if (bot.avatar === "upload") return "Custom image";

  const resolved = resolveBloubAvatar(bot);

  return `${titleCase(resolved.style)} · ${titleCase(resolved.form)} · ${titleCase(resolved.color)}`;
}

/** Shared Bloub identity picker reused by Bot avatars and Project icons. */
export function BloubIdentityPicker({
  entityId,
  entityName,
  value,
  label,
  changeLabel,
  editLabel,
  summary,
  description,
  clearLabel,
  allowUpload = false,
  alwaysBloub = false,
  renderPreview,
  onSelect,
  onUpload,
  busy,
  error,
  errorTitle,
  defaultExpanded = false,
  previewTestId = "avatar-live-preview",
  showSummary = false,
}: {
  entityId: string;
  entityName: string;
  value: string;
  label: string;
  changeLabel: string;
  editLabel: string;
  summary: string;
  description: string;
  clearLabel: string;
  allowUpload?: boolean;
  alwaysBloub?: boolean;
  renderPreview: (opts: {
    previewValue: string;
    size: number;
    className: string;
    thinking: boolean;
    follow: boolean;
    expanded: boolean;
  }) => ReactNode;
  onSelect: (nextValue: string) => void;
  onUpload?: (file: File) => void;
  busy: boolean;
  error?: unknown;
  errorTitle: string;
  defaultExpanded?: boolean;
  previewTestId?: string;
  showSummary?: boolean;
}) {
  const file = useRef<HTMLInputElement>(null);
  const parsed = parseBloubAvatar(value);
  const fallback = resolveBloubAvatar({ id: entityId, name: entityName, avatar: value });
  const [editing, setEditing] = useState(defaultExpanded);
  const [mode, setMode] = useState<AvatarMode>(() => initialMode(entityId, entityName, value, allowUpload));
  const [previewState, setPreviewState] = useState<PreviewState>("idle");
  const [notice, setNotice] = useState("");
  const [prevValue, setPrevValue] = useState(value);

  // Follow external changes (for example after saving or clearing) without overriding active tab edits.
  if (value !== prevValue) {
    setPrevValue(value);

    if (allowUpload && value === "upload") setMode("upload");
    else if (parsed) setMode(parsed.style);
  }

  const activeForm = parsed?.form ?? fallback.form;
  const activeColor = parsed?.color ?? fallback.color;
  const variant = mode === "flat" ? "flat" : "plush";

  function selectBloub(nextValue: string) {
    setNotice("");
    onSelect(nextValue);
  }

  function selectForm(form: BloubFormId) {
    selectBloub(`bloub:${variant}:${form}:${activeColor}`);
  }

  function selectColor(color: BloubColorId) {
    selectBloub(`bloub:${variant}:${activeForm}:${color}`);
  }

  function handleModeChange(next: AvatarMode) {
    setMode(next);
    setNotice("");
  }

  function picked(image: File | undefined) {
    if (!image || !onUpload) return;

    if (!avatarTypes.has(image.type)) {
      setNotice("The avatar must be a PNG, JPEG, or WebP image.");

      return;
    }

    if (image.size > maxAvatarSize) {
      setNotice("The avatar image is larger than 5 MB.");

      return;
    }

    setNotice("");
    onUpload(image);
  }

  // For Bots, empty avatars always resolve to a built-in Bloub. For Projects, keep legacy/empty
  // values visible until the user explicitly picks a Bloub silhouette or color.
  const hasBloub = Boolean(parsed) || (alwaysBloub && value !== "upload");
  const currentCanonical = hasBloub ? fallback.canonical : "";

  const previewValue =
    mode === "upload" ? value : hasBloub ? `bloub:${mode}:${activeForm}:${activeColor}` : value;

  const isBloubPreview = parseBloubAvatar(previewValue) !== null;
  const modeOptions = allowUpload ? allModeOptions : bloubModeOptions;

  if (!editing) {
    return (
      <div className="flex items-center justify-between gap-3 px-4 py-3">
        <div className="flex min-w-0 items-center gap-3">
          <button
            type="button"
            aria-label={changeLabel}
            aria-description={summary}
            aria-expanded={false}
            onClick={() => setEditing(true)}
            data-testid={previewTestId}
            className="flex size-11 shrink-0 cursor-pointer items-center justify-center rounded-xl border border-border bg-muted/50 p-1 outline-none transition-colors hover:border-input focus-visible:ring-2 focus-visible:ring-ring"
          >
            {renderPreview({
              previewValue: value,
              size: 36,
              className: "size-full rounded-lg",
              thinking: false,
              follow: false,
              expanded: false,
            })}
          </button>
          <div className="min-w-0">
            <span className="block text-sm font-medium text-foreground">{label}</span>
            {showSummary ? (
              <span className="block truncate text-xs text-muted-foreground">{summary}</span>
            ) : null}
          </div>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-expanded={false}
          aria-label={editLabel}
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={() => setEditing(true)}
        >
          Edit
        </Button>
      </div>
    );
  }

  return (
    <div className="px-4 py-3.5">
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 flex-1 items-center gap-3.5">
          <div
            data-testid={previewTestId}
            className="flex size-20 shrink-0 items-center justify-center rounded-2xl border border-border bg-muted/50 p-1.5"
          >
            {renderPreview({
              previewValue,
              size: 68,
              className: "size-full rounded-xl",
              thinking: isBloubPreview && previewState === "thinking",
              follow: isBloubPreview && previewState === "idle",
              expanded: true,
            })}
          </div>
          <div className="min-w-0 flex-1">
            <span className="text-sm font-medium text-foreground">{label}</span>
            <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>
            <div className="mt-2 flex flex-wrap items-center gap-2">
              {isBloubPreview ? (
                <SegmentedControl
                  label="Preview state"
                  options={previewStateOptions}
                  value={previewState}
                  onChange={setPreviewState}
                />
              ) : null}
              {value ? (
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={busy}
                  className="max-sm:min-h-11 pointer-coarse:min-h-11"
                  onClick={() => {
                    selectBloub("");
                    setMode(resolveBloubAvatar({ id: entityId, name: entityName }).style);
                  }}
                >
                  {clearLabel}
                </Button>
              ) : null}
            </div>
          </div>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          aria-expanded={true}
          disabled={busy}
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={() => setEditing(false)}
        >
          Done
        </Button>
      </div>

      <div className="mt-4">
        <SegmentedControl
          label={`${label} style`}
          options={modeOptions}
          value={mode}
          onChange={handleModeChange}
        />
      </div>

      {mode !== "upload" ? (
        <div className="mt-3" aria-label={`${titleCase(mode)} ${label.toLowerCase()} options`}>
          <BloubCustomizer
            variant={mode}
            selectedForm={activeForm}
            selectedColor={activeColor}
            currentCanonical={currentCanonical}
            busy={busy}
            onSelectForm={selectForm}
            onSelectColor={selectColor}
          />
        </div>
      ) : null}

      {allowUpload && mode === "upload" ? (
        <div className="mt-3 rounded-xl border border-border bg-muted/40 p-3" aria-label="Upload avatar">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">PNG, JPEG, or WebP, at most 5 MB.</p>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={busy}
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              onClick={() => file.current?.click()}
            >
              Upload image
            </Button>
          </div>
        </div>
      ) : null}

      {allowUpload ? (
        <input
          ref={file}
          type="file"
          accept="image/png,image/jpeg,image/webp"
          className="sr-only"
          aria-label="Upload an avatar image"
          onChange={(event) => {
            picked(event.target.files?.[0]);
            event.target.value = "";
          }}
        />
      ) : null}

      {notice ? <p className="mt-2 text-xs text-red">{notice}</p> : null}
      {error ? (
        <div className="mt-3">
          <Failure title={errorTitle} error={error} />
        </div>
      ) : null}
    </div>
  );
}

/** The avatar section of Bot settings: compact summary row by default, expanding into the picker on edit. */
export function BotAvatarSettings({
  bot,
  defaultExpanded = false,
}: {
  bot: BotAvatarChoice;
  defaultExpanded?: boolean;
}) {
  const botId = useBotId();

  const choose = useMutation({
    mutationFn: (avatar: string) => saveBot(botId, (saved) => ({ ...saved, avatar })),
  });

  const upload = useMutation({
    mutationFn: async (image: File) => {
      await putBotAvatarImage({ path: { botId }, body: { file: image }, throwOnError: true });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getBotQueryKey({ path: { botId } }) }),
        queryClient.invalidateQueries({ queryKey: listBotsQueryKey() }),
      ]);
    },
  });

  return (
    <BloubIdentityPicker
      entityId={bot.id ?? ""}
      entityName={bot.name}
      value={bot.avatar ?? ""}
      label="Avatar"
      changeLabel="Change avatar"
      editLabel="Edit avatar"
      summary={avatarSummary(bot)}
      description="Plush and Flat animate during runs."
      clearLabel="Use default"
      allowUpload
      alwaysBloub
      busy={choose.isPending || upload.isPending}
      error={choose.error ?? upload.error}
      errorTitle="Could not save avatar"
      defaultExpanded={defaultExpanded}
      onSelect={(avatar) => choose.mutate(avatar)}
      onUpload={(image) => upload.mutate(image)}
      renderPreview={({ previewValue, size, className, thinking, follow }) => (
        <BotAvatar
          bot={{ ...bot, avatar: previewValue }}
          size={size}
          thinking={thinking}
          follow={follow}
          className={className}
        />
      )}
    />
  );
}

function BloubCustomizer({
  variant,
  selectedForm,
  selectedColor,
  currentCanonical,
  busy,
  onSelectForm,
  onSelectColor,
}: {
  variant: "plush" | "flat";
  selectedForm: BloubFormId;
  selectedColor: BloubColorId;
  currentCanonical: string;
  busy: boolean;
  onSelectForm: (form: BloubFormId) => void;
  onSelectColor: (color: BloubColorId) => void;
}) {
  return (
    <div className="space-y-3">
      <div>
        <p className="mb-1.5 text-xs font-medium text-muted-foreground">Silhouette</p>
        <div
          className="grid grid-cols-7 gap-1.5"
          role="group"
          aria-label={`${titleCase(variant)} silhouettes`}
        >
          {bloubForms.map((form) => {
            const canonical = `bloub:${variant}:${form}:${selectedColor}`;
            const selected = currentCanonical === canonical;

            return (
              <button
                key={form}
                type="button"
                aria-label={`${titleCase(variant)} ${titleCase(form)}`}
                aria-pressed={selected}
                title={titleCase(form)}
                disabled={busy}
                onClick={() => onSelectForm(form)}
                className={cn(
                  "flex h-11 items-center justify-center rounded-lg border p-1 outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60",
                  selected ? "border-primary bg-accent" : "border-border bg-card hover:border-input",
                )}
              >
                <FormPreview key={canonical} variant={variant} form={form} color={selectedColor} />
              </button>
            );
          })}
        </div>
      </div>

      <div>
        <p className="mb-1.5 text-xs font-medium text-muted-foreground">Color</p>
        <div
          className="flex flex-wrap items-center gap-1.5"
          role="group"
          aria-label={`${titleCase(variant)} colors`}
        >
          {bloubPalette.map((swatch) => {
            const canonical = `bloub:${variant}:${selectedForm}:${swatch.id}`;

            // Only highlight a swatch when a canonical Bloub icon is currently saved.
            const selected =
              currentCanonical === canonical || (Boolean(currentCanonical) && selectedColor === swatch.id);

            return (
              <button
                key={swatch.id}
                type="button"
                aria-label={`${titleCase(variant)} color ${titleCase(swatch.id)}`}
                aria-pressed={selected}
                title={titleCase(swatch.id)}
                disabled={busy}
                onClick={() => onSelectColor(swatch.id)}
                className={cn(
                  "flex size-8 items-center justify-center rounded-full border outline-none transition-shadow focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 pointer-coarse:size-11",
                  selected ? "border-primary ring-2 ring-primary/40" : "border-border hover:border-input",
                )}
              >
                <svg viewBox="0 0 24 24" className="size-5" aria-hidden>
                  <circle cx="12" cy="12" r="10" fill={swatch.light} />
                </svg>
              </button>
            );
          })}
        </div>
      </div>
    </div>
  );
}

function FormPreview({
  variant,
  form,
  color,
}: {
  variant: "plush" | "flat";
  form: BloubFormId;
  color: BloubColorId;
}) {
  const [available, setAvailable] = useState(true);

  if (!available)
    return (
      <span aria-hidden className="text-xs">
        {titleCase(form).slice(0, 3)}
      </span>
    );

  return (
    <BloubCanvas
      onAvailable={setAvailable}
      spec={{ style: variant, form, color }}
      size={32}
      paused
      className="block size-8"
    />
  );
}
