import { useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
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

const modeOptions: readonly { id: AvatarMode; label: string }[] = [
  { id: "plush", label: "Plush" },
  { id: "flat", label: "Flat" },
  { id: "upload", label: "Upload" },
];

const previewStateOptions: readonly { id: PreviewState; label: string }[] = [
  { id: "idle", label: "Idle" },
  { id: "thinking", label: "Thinking" },
];

function titleCase(id: string): string {
  return id.charAt(0).toUpperCase() + id.slice(1);
}

function initialMode(bot: BotAvatarChoice): AvatarMode {
  if (bot.avatar === "upload") return "upload";

  return resolveBloubAvatar(bot).style;
}

function avatarSummary(bot: BotAvatarChoice): string {
  if (bot.avatar === "upload") return "Custom image";

  const resolved = resolveBloubAvatar(bot);

  return `${titleCase(resolved.style)} · ${titleCase(resolved.form)} · ${titleCase(resolved.color)}`;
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
  const file = useRef<HTMLInputElement>(null);
  const resolved = resolveBloubAvatar(bot);
  const [editing, setEditing] = useState(defaultExpanded);
  const [mode, setMode] = useState<AvatarMode>(() => initialMode(bot));
  const [previewState, setPreviewState] = useState<PreviewState>("idle");

  const [notice, setNotice] = useState("");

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
      setMode("upload");
    },
  });

  const busy = choose.isPending || upload.isPending;
  const error = choose.error ?? upload.error;
  const { form: activeForm, color: activeColor } = resolved;

  function selectBloub(avatar: string) {
    setNotice("");
    choose.mutate(avatar);
  }

  function selectForm(form: BloubFormId) {
    const variant = mode === "flat" ? "flat" : "plush";
    selectBloub(`bloub:${variant}:${form}:${activeColor}`);
  }

  function selectColor(color: BloubColorId) {
    const variant = mode === "flat" ? "flat" : "plush";
    selectBloub(`bloub:${variant}:${activeForm}:${color}`);
  }

  function handleModeChange(next: AvatarMode) {
    setMode(next);
    setNotice("");
  }

  function picked(image: File | undefined) {
    if (!image) return;

    if (!avatarTypes.has(image.type)) {
      setNotice("The avatar must be a PNG, JPEG, or WebP image.");

      return;
    }

    if (image.size > maxAvatarSize) {
      setNotice("The avatar image is larger than 5 MB.");

      return;
    }

    setNotice("");
    upload.mutate(image);
  }

  const previewBot =
    mode === "upload" ? bot : { ...bot, avatar: `bloub:${mode}:${activeForm}:${activeColor}` };

  const isBloubPreview = previewBot.avatar !== "upload";

  if (!editing) {
    return (
      <div className="flex items-center justify-between gap-3 px-4 py-3">
        <div className="flex min-w-0 items-center gap-3">
          <button
            type="button"
            aria-label="Change avatar"
            aria-description={avatarSummary(bot)}
            aria-expanded={false}
            onClick={() => setEditing(true)}
            data-testid="avatar-live-preview"
            className="flex size-11 shrink-0 cursor-pointer items-center justify-center rounded-xl border border-border bg-muted/50 p-1 outline-none transition-colors hover:border-input focus-visible:ring-2 focus-visible:ring-ring"
          >
            <BotAvatar bot={bot} size={36} className="size-full rounded-lg" />
          </button>
          <div className="min-w-0">
            <span className="block text-sm font-medium text-foreground">Avatar</span>
          </div>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-expanded={false}
          aria-label="Edit avatar"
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
            data-testid="avatar-live-preview"
            className="flex size-20 shrink-0 items-center justify-center rounded-2xl border border-border bg-muted/50 p-1.5"
          >
            <BotAvatar
              bot={previewBot}
              size={68}
              thinking={isBloubPreview && previewState === "thinking"}
              follow={isBloubPreview && previewState === "idle"}
              className="size-full rounded-xl"
            />
          </div>
          <div className="min-w-0 flex-1">
            <span className="text-sm font-medium text-foreground">Avatar</span>
            <p className="mt-0.5 text-xs text-muted-foreground">Plush and Flat animate during runs.</p>
            <div className="mt-2 flex flex-wrap items-center gap-2">
              {isBloubPreview ? (
                <SegmentedControl
                  label="Preview state"
                  options={previewStateOptions}
                  value={previewState}
                  onChange={setPreviewState}
                />
              ) : null}
              {bot.avatar ? (
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={busy}
                  onClick={() => {
                    selectBloub("");
                    setMode(resolveBloubAvatar({ id: bot.id, name: bot.name }).style);
                  }}
                >
                  Use default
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
          onClick={() => setEditing(false)}
        >
          Done
        </Button>
      </div>

      <div className="mt-4">
        <SegmentedControl
          label="Avatar style"
          options={modeOptions}
          value={mode}
          onChange={handleModeChange}
        />
      </div>

      {mode !== "upload" ? (
        <div className="mt-3" aria-label={`${titleCase(mode)} avatar options`}>
          <BloubCustomizer
            variant={mode}
            selectedForm={activeForm}
            selectedColor={activeColor}
            currentCanonical={bot.avatar === "upload" ? "" : resolved.canonical}
            busy={busy}
            onSelectForm={selectForm}
            onSelectColor={selectColor}
          />
        </div>
      ) : null}

      {mode === "upload" ? (
        <div className="mt-3 rounded-xl border border-border bg-muted/40 p-3" aria-label="Upload avatar">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">PNG, JPEG, or WebP, at most 5 MB.</p>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={busy}
              onClick={() => file.current?.click()}
            >
              Upload image
            </Button>
          </div>
        </div>
      ) : null}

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

      {notice ? <p className="mt-2 text-xs text-red">{notice}</p> : null}
      {error ? (
        <div className="mt-3">
          <Failure title="Could not save avatar" error={error} />
        </div>
      ) : null}
    </div>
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
            const selected = currentCanonical === canonical || selectedColor === swatch.id;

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
                  "flex size-8 items-center justify-center rounded-full border outline-none transition-shadow focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60",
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
