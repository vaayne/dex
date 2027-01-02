import { useId, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import {
  getBotOptions,
  getBotQueryKey,
  listBotsQueryKey,
  listBotTemplatesOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { updateBotTemplate } from "../api/generated/sdk.gen";
import type { Bot, BotTemplate, BotTemplateAction } from "../api/generated/types.gen";
import { instructionChanges, useApp, type InstructionDraft } from "../lib/app-state";
import { errorText } from "../lib/queries";
import { diffTextLines, type TextDiffLine } from "../lib/text-diff";
import { cn } from "../lib/utils";
import { AdaptiveOverlay } from "./dialog";
import { Failure, Loading } from "./feedback";
import { SegmentedControl } from "./segmented-control";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Skeleton } from "./ui/skeleton";
import { StatusBadge, type StatusBadgeStatus, type StatusBadgeTone } from "./ui/status-badge";

export function TemplatePicker({
  templates,
  value,
  onChange,
  disabled = false,
  pending = false,
  error,
  retry,
}: {
  templates: BotTemplate[];
  value: string;
  onChange: (templateId: string) => void;
  disabled?: boolean;
  pending?: boolean;
  error?: unknown;
  retry?: () => void;
}) {
  const labelId = useId();

  return (
    <fieldset aria-labelledby={labelId} disabled={disabled} className="min-w-0 space-y-2">
      <legend id={labelId} className="text-xs font-medium text-foreground">
        Template
      </legend>
      <div className="space-y-2">
        <TemplateChoice
          templateId=""
          selected={!value}
          name="Blank"
          summary="Start with empty instructions."
          onSelect={() => onChange("")}
        />
        {pending
          ? [0, 1, 2].map((row) => <Skeleton key={row} className="h-20 w-full rounded-dex-group" />)
          : null}
        {templates.map((template) => (
          <TemplateChoice
            key={template.id}
            templateId={template.id}
            selected={value === template.id}
            name={template.name}
            summary={template.summary}
            instructions={template.instructions}
            onSelect={() => onChange(template.id)}
          />
        ))}
      </div>
      {error ? <Failure title="Could not load templates" error={error} retry={retry} /> : null}
    </fieldset>
  );
}

function TemplateChoice({
  templateId,
  selected,
  name,
  summary,
  instructions,
  onSelect,
}: {
  templateId: string;
  selected: boolean;
  name: string;
  summary: string;
  instructions?: string;
  onSelect: () => void;
}) {
  return (
    <div
      data-template-id={templateId || "blank"}
      className={cn(
        "rounded-dex-group border bg-card p-2",
        selected ? "border-border bg-accent/50" : "border-transparent",
      )}
    >
      <Button
        type="button"
        variant="ghost"
        aria-pressed={selected}
        onClick={onSelect}
        className="h-auto min-h-11 w-full flex-wrap justify-start gap-x-2 gap-y-1 px-2 py-1.5 text-left whitespace-normal"
      >
        <span className="font-medium text-foreground">{name}</span>
        <span className="text-xs font-normal text-muted-foreground">{summary}</span>
      </Button>
      {instructions !== undefined ? (
        <details className="group px-2 pb-1">
          <summary className="flex min-h-8 w-fit cursor-pointer list-none items-center gap-1 rounded-dex-field text-xs text-muted-foreground hover:text-foreground">
            <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" aria-hidden />
            Preview instructions
          </summary>
          <pre className="mt-2 max-h-56 overflow-auto rounded-dex-field bg-muted p-3 font-sans text-xs whitespace-pre-wrap [overflow-wrap:anywhere]">
            {instructions}
          </pre>
        </details>
      ) : null}
    </div>
  );
}

type Preview = {
  template: BotTemplate;
  instructions: string;
  instructionsHash: string;
};

type TemplateVariables = {
  action: BotTemplateAction;
  preview?: Preview;
  confirmedDraft?: InstructionDraft;
};

class TemplateConflict extends Error {}

type TemplateStatus = { label: string; status: StatusBadgeStatus; tone: StatusBadgeTone };

export function botTemplateStatus(bot: Bot): TemplateStatus {
  const appliedVersion = bot.templateVersion ?? 0;
  const latest = bot.templateLatestVersion ?? appliedVersion;

  if (bot.templateId && appliedVersion === 0)
    return { label: `Not yet applied · v${latest} available`, status: "ready", tone: "notice" };

  if (bot.templateUpdateAvailable)
    return {
      label: `Update available v${appliedVersion} → v${latest}`,
      status: "in_review",
      tone: "notice",
    };

  if (bot.templateCustomized) return { label: "Customized", status: "ready", tone: "notice" };

  return { label: "Up to date", status: "done", tone: "positive" };
}

export function BotTemplatePanel({
  botId,
  bot,
  readOnly = false,
}: {
  botId: string;
  bot: Bot;
  readOnly?: boolean;
}) {
  const client = useQueryClient();
  const templates = useQuery(listBotTemplatesOptions());
  const { draft, settleDraft, notify } = useApp();
  const [linkOpen, setLinkOpen] = useState(false);
  const [linkId, setLinkId] = useState("");
  const [unlinkOpen, setUnlinkOpen] = useState(false);
  const [preview, setPreview] = useState<Preview | null>(null);
  const [conflict, setConflict] = useState(false);
  const [recoveryError, setRecoveryError] = useState<unknown>();
  const [draftStep, setDraftStep] = useState(false);
  const template = templates.data?.templates.find((item) => item.id === bot.templateId);

  const mutation = useMutation({
    mutationFn: async (variables: TemplateVariables) => {
      const { data, error, response } = await updateBotTemplate({
        path: { botId },
        body: variables.action,
      });

      if (response?.status === 409) throw new TemplateConflict("Template apply conflict");

      if (error) throw new Error(errorText(error), { cause: response?.status });

      if (!data) throw new Error("The server returned no updated Bot.");

      return data;
    },
    onSuccess: (updated, variables) => {
      client.setQueryData(getBotOptions({ path: { botId } }).queryKey, updated);
      void client.invalidateQueries({ queryKey: getBotQueryKey({ path: { botId } }) });
      void client.invalidateQueries({ queryKey: listBotsQueryKey() });

      if (variables.action.action === "apply" && variables.confirmedDraft)
        settleDraft(variables.confirmedDraft);

      setLinkOpen(false);
      setUnlinkOpen(false);
      setPreview(null);
      setDraftStep(false);
      setConflict(false);
      notify(
        variables.action.action === "link"
          ? "Template linked. Your instructions were not changed."
          : variables.action.action === "unlink"
            ? "Template unlinked. Your instructions were not changed."
            : `${template?.name ?? "Template"} applied from the next message.`,
      );
    },
    onError: async (error, variables) => {
      if (!(error instanceof TemplateConflict) || !variables.preview) return;

      setDraftStep(false);

      try {
        const [latest, catalog] = await Promise.all([
          client.fetchQuery({
            ...getBotOptions({ path: { botId } }),
            staleTime: 0,
          }),
          client.fetchQuery({
            ...listBotTemplatesOptions(),
            staleTime: 0,
          }),
        ]);

        const refreshedTemplate =
          catalog.templates.find(
            (item) => item.id === (latest.templateId ?? variables.preview!.template.id),
          ) ?? variables.preview.template;

        setPreview({
          template: refreshedTemplate,
          instructions: latest.instructions,
          instructionsHash: latest.instructionsHash ?? "",
        });
        setRecoveryError(undefined);
        setConflict(true);
      } catch (cause) {
        setRecoveryError(cause);
      }
    },
  });

  const appliedVersion = bot.templateVersion ?? 0;
  const updateAvailable = Boolean(bot.templateUpdateAvailable || (bot.templateId && appliedVersion === 0));
  const canApply = Boolean(bot.templateCustomized || updateAvailable);

  const applyLabel = updateAvailable
    ? `Apply v${template?.version ?? bot.templateLatestVersion ?? 0}`
    : "Restore default";

  const status = botTemplateStatus(bot);

  async function openDiff() {
    if (!template) return;

    mutation.reset();
    setConflict(false);
    setRecoveryError(undefined);
    setDraftStep(false);

    if (bot.instructionsHash) {
      setPreview({
        template,
        instructions: bot.instructions,
        instructionsHash: bot.instructionsHash,
      });

      return;
    }

    try {
      const fresh = await client.fetchQuery({
        ...getBotOptions({ path: { botId } }),
        staleTime: 0,
      });

      setPreview({
        template,
        instructions: fresh.instructions,
        instructionsHash: fresh.instructionsHash ?? "",
      });
    } catch (cause) {
      notify(`Could not load saved instructions: ${errorText(cause)}`);
    }
  }

  function apply(confirmed?: InstructionDraft) {
    if (!preview || mutation.isPending) return;

    mutation.mutate({
      action: {
        action: "apply",
        templateId: preview.template.id,
        expectedVersion: preview.template.version,
        expectedInstructionsHash: preview.instructionsHash,
      },
      preview,
      confirmedDraft: confirmed,
    });
  }

  function requestApply() {
    if (!preview) return;

    const changes = instructionChanges(draft, { instructions: preview.instructions });

    if (changes.instructions !== undefined) {
      setDraftStep(true);

      return;
    }

    apply(undefined);
  }

  if (templates.isPending) return <Loading label="Loading Bot template" rows={1} bare className="mb-3" />;

  if (!bot.templateId) {
    return (
      <div className="mb-3 space-y-3 rounded-dex-group border border-border bg-popover p-3.5 shadow-inset-card">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <p className="text-sm font-medium">Built-in template</p>
            <p className="text-xs text-muted-foreground">Not linked</p>
          </div>
          {!readOnly ? (
            <Button
              type="button"
              size="sm"
              variant="secondary"
              disabled={Boolean(templates.error)}
              onClick={() => setLinkOpen(!linkOpen)}
            >
              {linkOpen ? "Cancel linking" : "Link template"}
            </Button>
          ) : null}
        </div>
        {templates.error ? (
          <Failure
            title="Could not load templates"
            error={templates.error}
            retry={() => void templates.refetch()}
          />
        ) : null}
        {linkOpen && !readOnly ? (
          <div className="space-y-3 border-t border-border pt-3">
            <p className="text-xs text-muted-foreground">
              Linking records the template for future updates and preserves your existing instructions.
            </p>
            <TemplatePicker templates={templates.data?.templates ?? []} value={linkId} onChange={setLinkId} />
            <div className="flex justify-end">
              <Button
                type="button"
                size="sm"
                disabled={!linkId || mutation.isPending}
                onClick={() => mutation.mutate({ action: { action: "link", templateId: linkId } })}
              >
                {mutation.isPending ? "Linking…" : "Link without applying"}
              </Button>
            </div>
          </div>
        ) : null}
        {mutation.isError && !(mutation.error instanceof TemplateConflict) ? (
          <Failure title="Could not link template" error={mutation.error} />
        ) : null}
      </div>
    );
  }

  return (
    <div className="mb-3 space-y-3 rounded-dex-group border border-border bg-popover p-3.5 shadow-inset-card">
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant="secondary">{template?.name ?? bot.templateId}</Badge>
        <span className="text-xs text-muted-foreground">v{bot.templateVersion ?? 0}</span>
        <StatusBadge status={status.status} tone={status.tone} label={status.label} size="sm" />
      </div>
      {templates.error ? (
        <Failure
          title="Could not load templates"
          error={templates.error}
          retry={() => void templates.refetch()}
        />
      ) : null}
      {template && !templates.error ? (
        <p className="text-xs text-muted-foreground">{template.summary}</p>
      ) : null}
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          size="sm"
          variant="secondary"
          disabled={!template}
          onClick={() => void openDiff()}
        >
          View diff
        </Button>
        {!readOnly && canApply ? (
          <Button type="button" size="sm" disabled={!template} onClick={() => void openDiff()}>
            {applyLabel}
          </Button>
        ) : null}
        {!readOnly ? (
          <Button type="button" size="sm" variant="ghost" onClick={() => setUnlinkOpen(true)}>
            Unlink
          </Button>
        ) : null}
      </div>
      {unlinkOpen && !readOnly ? (
        <div className="space-y-2 rounded-dex-field bg-muted p-3 text-xs">
          <p>Unlink {template?.name ?? bot.templateId}? Your current instructions stay intact.</p>
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              size="xs"
              variant="destructive"
              disabled={mutation.isPending}
              onClick={() => mutation.mutate({ action: { action: "unlink" } })}
            >
              {mutation.isPending ? "Unlinking…" : "Unlink template"}
            </Button>
            <Button
              type="button"
              size="xs"
              variant="ghost"
              disabled={mutation.isPending}
              onClick={() => setUnlinkOpen(false)}
            >
              Cancel
            </Button>
          </div>
        </div>
      ) : null}
      {mutation.isError && !(mutation.error instanceof TemplateConflict) && !preview ? (
        <Failure title="Could not update template" error={mutation.error} />
      ) : null}
      {preview ? (
        <TemplateDiffOverlay
          preview={preview}
          applyLabel={applyLabel}
          canApply={canApply && !readOnly}
          pending={mutation.isPending}
          error={
            mutation.isError && !(mutation.error instanceof TemplateConflict) ? mutation.error : undefined
          }
          conflict={conflict}
          recoveryError={recoveryError}
          draftStep={draftStep}
          onClose={() => {
            if (!mutation.isPending) setPreview(null);
          }}
          onApply={requestApply}
          onConfirmDraft={() => {
            const value = draft?.instructions;

            if (value === undefined) {
              setDraftStep(false);

              return;
            }

            const confirmed = { instructions: value };
            setDraftStep(false);
            apply(confirmed);
          }}
          onCancelDraft={() => setDraftStep(false)}
        />
      ) : null}
    </div>
  );
}

function TemplateDiffOverlay({
  preview,
  applyLabel,
  canApply,
  pending,
  error,
  conflict,
  recoveryError,
  draftStep,
  onClose,
  onApply,
  onConfirmDraft,
  onCancelDraft,
}: {
  preview: Preview;
  applyLabel: string;
  canApply: boolean;
  pending: boolean;
  error?: unknown;
  conflict: boolean;
  recoveryError?: unknown;
  draftStep: boolean;
  onClose: () => void;
  onApply: () => void;
  onConfirmDraft: () => void;
  onCancelDraft: () => void;
}) {
  const [layout, setLayout] = useState<"unified" | "split">("unified");

  const lines = useMemo(() => diffTextLines(preview.instructions, preview.template.instructions), [preview]);
  const changed = lines.some((line) => line.kind !== "same");

  return (
    <AdaptiveOverlay
      wide
      title={draftStep ? "Replace unsaved draft?" : `${preview.template.name} template diff`}
      description={
        draftStep
          ? "Applying the template replaces the confirmed unsaved instructions draft. Edits made while the request runs are kept."
          : `Saved instructions compared with ${preview.template.name} v${preview.template.version}.`
      }
      pending={pending}
      onClose={onClose}
      footer={
        draftStep ? (
          <>
            <Button type="button" variant="secondary" disabled={pending} onClick={onCancelDraft}>
              Back to diff
            </Button>
            <Button type="button" disabled={pending || !preview.instructionsHash} onClick={onConfirmDraft}>
              Replace draft and apply
            </Button>
          </>
        ) : (
          <>
            <Button type="button" variant="secondary" disabled={pending} onClick={onClose}>
              Close
            </Button>
            {canApply ? (
              <Button type="button" disabled={pending || !preview.instructionsHash} onClick={onApply}>
                {pending ? "Applying…" : applyLabel}
              </Button>
            ) : null}
          </>
        )
      }
    >
      {draftStep ? null : (
        <>
          {conflict ? (
            <div role="alert" className="rounded-dex-field bg-orange-tint p-3 text-xs text-orange">
              Instructions changed in another session. The diff now uses the latest saved text. Review it and
              explicitly apply again if that is still what you want.
            </div>
          ) : null}
          {recoveryError ? (
            <Failure title="Could not refresh the changed instructions" error={recoveryError} />
          ) : null}
          {error ? <Failure title="Could not apply template" error={error} /> : null}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <SegmentedControl
              label="Diff layout"
              value={layout}
              onChange={setLayout}
              options={[
                { id: "unified", label: "Unified" },
                { id: "split", label: "Side by side" },
              ]}
            />
            <p className="text-xs text-muted-foreground">
              {changed ? "Saved → template" : "No text differences"}
            </p>
          </div>
          {changed ? (
            layout === "unified" ? (
              <UnifiedDiff lines={lines} />
            ) : (
              <SplitDiff lines={lines} />
            )
          ) : (
            <p className="rounded-dex-field bg-muted p-3 text-xs text-muted-foreground">
              Saved instructions already match this template.
            </p>
          )}
        </>
      )}
    </AdaptiveOverlay>
  );
}

function DiffLine({ line }: { line: TextDiffLine }) {
  const removed = line.kind === "removed";
  const added = line.kind === "added";

  return (
    <li
      className={cn(
        "grid grid-cols-[2rem_2rem_1.25rem_minmax(0,1fr)] gap-1 px-2 py-1 font-mono text-xs whitespace-pre-wrap [overflow-wrap:anywhere]",
        removed && "bg-red-tint/60 text-red",
        added && "bg-green-tint/60 text-green",
      )}
    >
      <span className="text-right text-muted-foreground tabular-nums">{line.before ?? ""}</span>
      <span className="text-right text-muted-foreground tabular-nums">{line.after ?? ""}</span>
      <span aria-hidden>{removed ? "−" : added ? "+" : " "}</span>
      <span>{line.text || " "}</span>
    </li>
  );
}

function UnifiedDiff({ lines }: { lines: TextDiffLine[] }) {
  return (
    <div className="min-w-0 overflow-hidden rounded-dex-field border border-border bg-card">
      <div className="grid grid-cols-[2rem_2rem_1.25rem_minmax(0,1fr)] gap-1 border-b border-border bg-muted px-2 py-1.5 text-dex-micro text-muted-foreground">
        <span className="text-right">Saved</span>
        <span className="text-right">Template</span>
        <span />
        <span>Instructions</span>
      </div>
      <ol className="divide-y divide-border/60 overflow-x-auto">
        {lines.map((line) => (
          <DiffLine key={`${line.kind}:${line.before ?? 0}:${line.after ?? 0}`} line={line} />
        ))}
      </ol>
    </div>
  );
}

type SideRow = { id: number; left?: TextDiffLine; right?: TextDiffLine };

function sideRows(lines: TextDiffLine[]): SideRow[] {
  const rows: SideRow[] = [];
  let index = 0;

  while (index < lines.length) {
    const line = lines[index]!;

    if (line.kind === "same") {
      rows.push({ id: rows.length, left: line, right: line });
      index += 1;
      continue;
    }

    const left: TextDiffLine[] = [];
    const right: TextDiffLine[] = [];

    while (index < lines.length && lines[index]!.kind !== "same") {
      const change = lines[index]!;

      if (change.kind === "removed") left.push(change);
      else right.push(change);

      index += 1;
    }

    for (let row = 0; row < Math.max(left.length, right.length); row += 1)
      rows.push({ id: rows.length, left: left[row], right: right[row] });
  }

  return rows;
}

function SideCell({ line, side }: { line?: TextDiffLine; side: "before" | "after" }) {
  if (!line) return <li aria-hidden className="min-h-8 bg-muted/40" />;

  const number = side === "before" ? line.before : line.after;

  return (
    <li
      className={cn(
        "flex min-h-8 gap-2 px-2 py-1 font-mono text-xs whitespace-pre-wrap [overflow-wrap:anywhere]",
        line.kind === "removed" && "bg-red-tint/60 text-red",
        line.kind === "added" && "bg-green-tint/60 text-green",
      )}
    >
      <span className="w-8 shrink-0 text-right text-muted-foreground tabular-nums">{number ?? ""}</span>
      <span>{line.text || " "}</span>
    </li>
  );
}

function SplitDiff({ lines }: { lines: TextDiffLine[] }) {
  const rows = sideRows(lines);

  return (
    <div className="grid min-w-0 gap-3 sm:grid-cols-2">
      {(["before", "after"] as const).map((side) => (
        <section
          key={side}
          className="min-w-0 overflow-hidden rounded-dex-field border border-border bg-card"
        >
          <h4 className="border-b border-border bg-muted px-3 py-2 text-xs font-medium">
            {side === "before" ? "Saved instructions" : "Template instructions"}
          </h4>
          <ol className="divide-y divide-border/60">
            {rows.map((row) => (
              <SideCell
                key={`${side}:${row.id}`}
                line={side === "before" ? row.left : row.right}
                side={side}
              />
            ))}
          </ol>
        </section>
      ))}
    </div>
  );
}
