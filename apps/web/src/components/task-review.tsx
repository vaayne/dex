import { useContext, useRef, useState, useSyncExternalStore } from "react";
import { useBlocker } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronRight,
  CircleAlert,
  Maximize2,
  MessageSquarePlus,
  MoreHorizontal,
} from "lucide-react";
import { listArtifactVersionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { createTaskEntry, updateTask } from "../api/generated/sdk.gen";
import type { TaskEntry, TaskFeedbackItem, TaskReview, TaskSummary } from "../api/generated/types.gen";
import { invalidateTasks } from "../lib/change-stream";
import { ArtifactPreviewVisibility } from "../lib/native-host";
import { cn } from "../lib/utils";
import { SideDrawer } from "./dialog";
import { ReviewEvidence, ordinal } from "./review-evidence";
import { SegmentedControl } from "./segmented-control";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Textarea } from "./ui/textarea";

function subscribe(refresh: () => void) {
  window.addEventListener("storage", refresh);

  return () => window.removeEventListener("storage", refresh);
}

function useLater(task: TaskSummary) {
  const key = `dex:owner:later:${task.id}:${task.reviewEntryId}`;

  const later = useSyncExternalStore(
    subscribe,
    () => localStorage.getItem(key) === "1",
    () => false,
  );

  return {
    later,
    toggle: () => {
      if (later) localStorage.removeItem(key);
      else localStorage.setItem(key, "1");
      window.dispatchEvent(new Event("storage"));
    },
  };
}

export function ReviewSummary({ task }: { task: TaskSummary }) {
  const { later } = useLater(task);
  const r = task.review;

  if (later && r)
    return <span className="block text-xs text-muted-foreground">Saved for later · 1 · {r.gap}</span>;

  if (!r)
    return task.status === "in_review" ? (
      <span className="block whitespace-pre-wrap">{task.acceptanceResult}</span>
    ) : null;

  return <ReviewText review={r} />;
}

function ReviewText({ review: r }: { review: TaskReview }) {
  return (
    <span className="block space-y-1 text-sm wrap-anywhere">
      <span className="block font-medium">
        {r.type === "plan" ? "Plan" : r.type === "diagnostic" ? "Diagnosis" : "Result"} · {r.summary}
      </span>
      <span className="block text-orange">
        {r.type === "diagnostic" ? "Original goal" : "Gap"} · {r.gap}
      </span>
      <span className="block text-muted-foreground">Next · {r.next}</span>
    </span>
  );
}

type ReviewItem = TaskReview["items"][number];

function InlineEvidenceImage({ url, onZoom }: { url: string; onZoom: () => void }) {
  const [, , , id, , n] = url.split("#")[0].split("/");
  const visible = useContext(ArtifactPreviewVisibility);
  const [failed, setFailed] = useState(false);

  const { data, isError } = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: id } }),
    enabled: visible && Boolean(id),
  });

  if (!visible) return null;
  const v = data?.versions.find((x) => x.version === Number(n));

  if (!v || failed) {
    return (
      <p className="py-4 text-center text-xs text-muted-foreground">
        {failed || isError || data ? "Evidence unavailable" : "Checking evidence…"}
      </p>
    );
  }

  if (!v.mimeType.startsWith("image/")) {
    return (
      <a
        className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-medium text-foreground underline underline-offset-2"
        target="_blank"
        rel="noreferrer"
        href={url}
      >
        {v.fileName} · v{n}
      </a>
    );
  }

  return (
    <button
      type="button"
      onClick={onZoom}
      aria-label="Inspect evidence full screen"
      className="group relative block w-full cursor-zoom-in overflow-hidden rounded-dex-row border border-border/70 bg-card p-1 text-left transition-colors hover:border-border"
    >
      <img
        src={url}
        onError={() => setFailed(true)}
        alt={v.fileName}
        className="mx-auto max-h-64 w-auto max-w-full rounded-dex-row object-contain"
      />
    </button>
  );
}

function InlineItemEvidence({
  item,
  prior,
  onZoom,
}: {
  item: ReviewItem;
  prior?: ReviewItem;
  onZoom: () => void;
}) {
  const [phone, setPhone] = useState(false);
  const [preferBefore, setPreferBefore] = useState(false);
  const baseline = item.before !== undefined || item.beforeUrl || item.mobileBeforeUrl ? undefined : prior;
  const old = item.beforeUrl ?? baseline?.afterUrl;
  const oldMobile = item.mobileBeforeUrl ?? baseline?.mobileAfterUrl;
  const desktop = old || item.afterUrl;
  const mobile = oldMobile || item.mobileAfterUrl;

  if (!desktop && !mobile) return null;

  const usePhone = Boolean(mobile && (phone || !desktop));
  const first = usePhone ? oldMobile : old;
  const last = usePhone ? item.mobileAfterUrl : item.afterUrl;
  const canCompare = Boolean(first);
  const before = preferBefore && canCompare;
  const url = before ? first : last;

  if (!url) return null;

  return (
    <div className="space-y-2 rounded-dex-field border border-border/70 bg-card/80 p-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        {canCompare ? (
          <SegmentedControl
            label="Compare evidence"
            className="h-7 p-0.5 text-xs [&_button]:h-6 [&_button]:px-2.5"
            options={[
              { id: "before", label: "修改前" },
              { id: "after", label: "修改后" },
            ]}
            value={before ? "before" : "after"}
            onChange={(value) => setPreferBefore(value === "before")}
          />
        ) : (
          <span className="text-dex-micro font-medium text-muted-foreground">交付证据</span>
        )}
        <div className="flex items-center gap-1">
          {desktop && mobile ? (
            <SegmentedControl
              label="Viewport"
              className="h-7 p-0.5 text-xs [&_button]:h-6 [&_button]:px-2"
              options={[
                { id: "desktop", label: "Desktop" },
                { id: "phone", label: "Phone" },
              ]}
              value={usePhone ? "phone" : "desktop"}
              onChange={(value) => setPhone(value === "phone")}
            />
          ) : null}
          <Button type="button" variant="ghost" size="xs" onClick={onZoom}>
            <Maximize2 className="size-3" />
            Zoom
          </Button>
        </div>
      </div>
      <InlineEvidenceImage key={url} url={url} onZoom={onZoom} />
    </div>
  );
}

type Draft = { entry: number; revision: number; review: TaskReview; items: TaskFeedbackItem[] };

export function ReviewPanel({
  task,
  entries,
  onDirty,
  onOpen,
  mode = "inline",
}: {
  task: TaskSummary;
  entries: TaskEntry[];
  onDirty: (dirty: boolean) => void;
  onOpen?: () => void;
  mode?: "inline" | "compact";
}) {
  const client = useQueryClient();
  const { later, toggle } = useLater(task);
  const [draft, setDraft] = useState<Draft>();
  const [checking, setChecking] = useState<"accept" | "feedback">();
  const [open, setOpen] = useState(false);
  const [zoom, setZoom] = useState(false);
  const [collapsed, setCollapsed] = useState(false);
  const [selected, select] = useState<number>();
  const [editingItems, setEditingItems] = useState<Record<number, boolean>>({});
  const scroll = useRef<HTMLDivElement>(null);
  const notes = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const r = draft?.review ?? task.review;
  const entry = draft?.entry ?? task.reviewEntryId;
  const items = draft?.items ?? [];
  const stale = !!draft && (draft.entry !== task.reviewEntryId || draft.revision !== task.revision);
  useBlocker({
    disabled: !draft,
    enableBeforeUnload: !!draft,
    shouldBlockFn: () => !window.confirm("Discard your review draft?"),
  });

  function edit(next: TaskFeedbackItem[]) {
    setChecking(undefined);
    setDraft(
      next.length && r && entry
        ? { entry, revision: draft?.revision ?? task.revision, review: r, items: next }
        : undefined,
    );
    onDirty(next.length > 0);
  }

  const send = useMutation({
    mutationFn: async (accept: boolean) => {
      const args = {
        path: { taskKey: task.key },
        headers: { "If-Match": draft?.revision ?? task.revision },
        throwOnError: true as const,
      };

      if (accept) await updateTask({ ...args, body: { status: "done" } });
      else await createTaskEntry({ ...args, body: { reviewEntryId: entry, items } });
    },
    onSuccess: () => {
      edit([]);
      setEditingItems({});
      setOpen(false);
    },
    onSettled: () => invalidateTasks(client),
  });

  if (!r || !entry) return null;
  const previous = entries.find((x) => x.id === r.previousEntryId && x.review?.type === r.type)?.review;

  const comments = entries
    .filter((x) => previous && x.reviewEntryId === r.previousEntryId)
    .flatMap((x) => (x.items ?? []).map((item) => ({ ...item, entryId: x.id })))
    .filter((x) => x.action !== "agree");

  const plan = entries.find((x) => x.id === r.planEntryId)?.review;
  const changes = items.some((i) => i.action !== "agree");

  const incomplete = items.some(
    (i) =>
      (i.action !== "agree" && !i.text?.trim()) ||
      (i.action === "defer" && (!i.owner?.trim() || !i.resume?.trim())),
  );

  const canAccept = r.type !== "plan" && !task.blocked && !changes && task.status === "in_review";

  const active =
    r.items.find((i) => i.number === selected) ??
    r.items.find((i) => comments.some((c) => c.number === i.number)) ??
    r.items.find((i) => {
      const prior = previous?.items.find((x) => x.number === i.number);

      return (
        !prior ||
        prior.change !== i.change ||
        prior.sample !== i.sample ||
        prior.before !== i.before ||
        prior.after !== i.after ||
        prior.beforeUrl !== i.beforeUrl ||
        prior.afterUrl !== i.afterUrl ||
        prior.mobileBeforeUrl !== i.mobileBeforeUrl ||
        prior.mobileAfterUrl !== i.mobileAfterUrl
      );
    }) ??
    r.items[0];

  const index = r.items.indexOf(active);
  const current = items.find((i) => i.number === active.number);
  const other = items.filter((i) => i.number !== active.number);
  const prior = previous?.items.find((x) => x.number === active.number);
  const locked = stale || send.isPending;
  const kind = r.type === "plan" ? "方案" : r.type === "diagnostic" ? "诊断" : "成果";
  let version = 1;

  for (let id = r.previousEntryId; id;) {
    const prev = entries.find((x) => x.id === id)?.review;

    if (!prev) break;
    version++;
    id = prev.previousEntryId;
  }

  function choose(number: number) {
    setCollapsed(false);
    select(number);
    scroll.current?.scrollTo(0, 0);
    notes.current?.scrollTo(0, 0);
  }

  function back() {
    if (send.isPending) return;

    if (zoom) setZoom(false);
    else if (checking) {
      if (!items.length) edit([]);
      else setChecking(undefined);
    } else setOpen(false);
  }

  function openFullscreen(itemNumber?: number) {
    if (later) toggle();

    if (itemNumber !== undefined) select(itemNumber);
    onOpen?.();
    setOpen(true);
  }

  const reviewDrawer = (
    <SideDrawer
      title="Review"
      open={open}
      onOpenChange={(next) => {
        if (!next) back();
      }}
      className="flex h-dvh border-0! max-w-none flex-col gap-0 overflow-hidden rounded-none bg-card p-0 text-foreground sm:max-w-none"
    >
      <header
        inert={zoom}
        className="flex h-12.5 shrink-0 items-center gap-3 border-b px-3.5 md:h-17 md:gap-4 md:px-6"
      >
        <Button
          variant="ghost"
          aria-label="Back"
          onClick={back}
          className="px-0 text-xl font-extrabold md:text-2xl"
        >
          Dex<span className="-ml-1 text-primary">.</span>
        </Button>
        <span className="border-l pl-3">{kind}审阅</span>
        <span className="truncate text-xs text-muted-foreground">/　{task.key}</span>
        <Button
          variant="ghost"
          className="ml-auto px-1 text-xs text-muted-foreground"
          disabled={send.isPending}
          onClick={back}
        >
          返回
        </Button>
      </header>
      {stale && (
        <p role="alert" className="px-4 py-2 text-orange">
          Previous draft · review #{entry}. The task changed. This draft is read-only.
        </p>
      )}
      {send.isError && !stale && (
        <p role="alert" className="px-4 py-2 text-orange">
          Check the latest timeline before retrying. Your draft is still here.
        </p>
      )}
      {checking ? (
        <div className="m-auto flex max-h-full min-h-0 w-full max-w-lg flex-col gap-5 p-6 wrap-anywhere">
          <h2 className="text-xl font-semibold">
            {checking === "accept" ? "通过本次" + kind + "？" : "一次发送以下意见？"}
          </h2>
          <div className="space-y-4 overflow-auto">
            <p>{r.summary}</p>
            <p className="text-orange">{r.gap}</p>
            {items.map((i) => (
              <div key={i.number}>
                <strong>
                  {i.number}. {r.items.find((x) => x.number === i.number)?.change}
                </strong>
                <p className="whitespace-pre-wrap">
                  {i.action} {i.text} {i.owner} {i.resume}
                </p>
              </div>
            ))}
            <p>
              {r.type === "plan" ? "请在任务中单独回答方案问题。" : "通过只会结束任务。"}
              合并、部署及其他外部操作需单独授权。
            </p>
          </div>
          <div className="flex justify-end gap-3">
            <Button variant="outline" onClick={back} disabled={send.isPending}>
              返回修改
            </Button>
            <Button
              variant="accent"
              disabled={locked || (checking === "accept" ? !canAccept : incomplete)}
              onClick={() => send.mutate(checking === "accept")}
            >
              {checking === "accept" ? "确认通过" : "发送意见"}
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col md:grid md:grid-cols-[1fr_clamp(22.5rem,30vw,27.5rem)] md:grid-rows-[minmax(0,1fr)_auto]">
          <div ref={scroll} className="min-h-0 flex-1 overflow-y-auto md:contents">
            <ReviewEvidence
              key={entry + "-" + active.number}
              item={active}
              prior={prior}
              index={index}
              count={r.items.length}
              move={(step) => choose(r.items[(index + step + r.items.length) % r.items.length].number)}
              zoom={zoom}
              toggle={() => setZoom(!zoom)}
            />
            <aside inert={zoom} className="flex min-h-0 min-w-0 flex-col wrap-anywhere md:border-l">
              <div ref={notes} className="px-5 py-5 md:flex-1 md:overflow-auto md:px-6 md:py-8">
                <p className="text-xs font-semibold text-primary">
                  第 {version} 版　·　{r.items.length} 项改动
                </p>
                <h1 className="mt-1.5 mb-3.5 text-xl font-extrabold md:mt-3 md:mb-5 md:text-2xl">
                  {r.summary}
                </h1>
                {r.items.map((i) => {
                  const expanded = i === active && !collapsed;
                  const item = items.find((x) => x.number === i.number);

                  return (
                    <div key={i.number} className="border-t">
                      <Button
                        variant="ghost"
                        aria-expanded={expanded}
                        className="h-auto min-h-12 w-full justify-start gap-3 rounded-none px-0 py-2 text-left text-base font-semibold whitespace-normal aria-expanded:bg-transparent aria-expanded:text-primary md:min-h-15"
                        onClick={() => (expanded ? setCollapsed(true) : choose(i.number))}
                      >
                        <span className="font-mono text-xs font-normal">{ordinal(i.number)}</span>
                        {i.change}
                        <span className="ml-auto text-xs">
                          {item ? (
                            item.action === "comment" ? (
                              "已写意见"
                            ) : (
                              item.action
                            )
                          ) : expanded ? (
                            <ChevronDown />
                          ) : (
                            <ChevronRight />
                          )}
                        </span>
                      </Button>
                      {expanded && (
                        <div className="relative pb-5 pl-8">
                          {comments
                            .filter((c) => c.number === i.number)
                            .map((c) => (
                              <blockquote
                                key={c.entryId}
                                className="mb-3 border-l-2 pl-2.5 text-xs leading-5 whitespace-pre-wrap text-muted-foreground"
                              >
                                上次意见 · {c.text} {c.owner} {c.resume}
                              </blockquote>
                            ))}
                          <p className="mb-3 leading-relaxed whitespace-pre-wrap">{i.after}</p>
                          <fieldset disabled={locked} className="space-y-2">
                            <Textarea
                              ref={input}
                              className="h-19 rounded-dex-field bg-popover py-2.5 text-sm"
                              aria-label={current?.action === "defer" ? "Dependency" : "Feedback"}
                              placeholder={current?.action === "defer" ? "Dependency" : "对这一项写意见…"}
                              value={current?.text ?? ""}
                              onChange={(e) => {
                                const text = e.target.value;

                                if (current?.action === "defer") edit([...other, { ...current, text }]);
                                else
                                  edit(
                                    text ? [...other, { number: i.number, action: "comment", text }] : other,
                                  );
                              }}
                            />
                            {current?.action === "defer" && (
                              <>
                                <Input
                                  aria-label="Owner"
                                  placeholder="Owner"
                                  value={current.owner ?? ""}
                                  onChange={(e) => edit([...other, { ...current, owner: e.target.value }])}
                                />
                                <Input
                                  aria-label="Resume when"
                                  placeholder="Resume when…"
                                  value={current.resume ?? ""}
                                  onChange={(e) => edit([...other, { ...current, resume: e.target.value }])}
                                />
                              </>
                            )}
                          </fieldset>
                          <details className="absolute bottom-5 left-0">
                            <summary
                              aria-label="Item options"
                              className="cursor-pointer list-none text-muted-foreground"
                            >
                              <MoreHorizontal className="size-4" />
                            </summary>
                            <div className="absolute bottom-full z-10 flex rounded-dex-field border bg-card p-1 shadow-lg">
                              {(["agree", "defer"] as const).map((action) => (
                                <Button
                                  key={action}
                                  size="sm"
                                  variant="ghost"
                                  disabled={locked || (!!current && current.action !== action)}
                                  onClick={() =>
                                    edit(current ? other : [...other, { number: i.number, action }])
                                  }
                                >
                                  {current ? "Cancel " : ""}
                                  {action === "agree" ? "Agree" : "Defer"}
                                </Button>
                              ))}
                            </div>
                          </details>
                        </div>
                      )}
                    </div>
                  );
                })}
                <p className="flex items-start gap-2 py-4 text-xs leading-5 text-orange md:pb-5">
                  <CircleAlert className="mt-0.5 size-4 shrink-0" />
                  {r.type === "diagnostic" ? "原目标 · " : ""}
                  {r.gap}
                </p>
                <details className="space-y-2 border-t py-4 text-xs leading-5 whitespace-pre-wrap text-muted-foreground">
                  <summary className="cursor-pointer">验证记录与技术详情</summary>
                  <p>{r.next}</p>
                  {r.items.map((i) => (
                    <p key={i.number}>
                      {i.number}. {i.sample}
                    </p>
                  ))}
                  {r.details}
                  {plan && (
                    <p>
                      Reference plan · #{r.planEntryId} {plan.summary}
                      {plan.items.map((i) => (
                        <span className="block" key={i.number}>
                          {i.number}. {i.change}
                        </span>
                      ))}
                    </p>
                  )}
                </details>
                {draft && (
                  <Button variant="ghost" disabled={send.isPending} onClick={() => edit([])}>
                    Discard draft
                  </Button>
                )}
              </div>
            </aside>
          </div>
          <footer
            inert={zoom}
            className="grid shrink-0 grid-cols-2 gap-3 border-t bg-card px-4 py-3 md:col-start-2 md:border-l md:px-6 md:py-4"
          >
            <Button
              variant="outline"
              className="h-11 rounded-dex-field font-semibold"
              disabled={locked || incomplete}
              onClick={() => {
                if (items.length) setChecking("feedback");
                else {
                  setCollapsed(false);
                  requestAnimationFrame(() => input.current?.focus());
                }
              }}
            >
              请求修改{items.length ? " · " + items.length : ""}
            </Button>
            {r.type === "plan" ? (
              <Button variant="ghost" onClick={back}>
                返回回答方案
              </Button>
            ) : (
              <Button
                variant="accent"
                className="h-11 rounded-dex-field font-semibold"
                disabled={!canAccept || locked}
                onClick={() => {
                  if (!draft) {
                    setDraft({ entry, revision: task.revision, review: r, items });
                    onDirty(true);
                  }

                  setChecking("accept");
                }}
              >
                通过{r.type === "diagnostic" ? "诊断" : ""}
              </Button>
            )}
          </footer>
        </div>
      )}
    </SideDrawer>
  );

  if (mode === "compact") {
    return (
      <section aria-label="Review" className="min-w-0 space-y-2 text-sm wrap-anywhere">
        <ReviewSummary task={task} />
        <div className="flex items-center gap-2">
          <Button size="sm" variant="outline" onClick={() => openFullscreen()}>
            {draft ? "Resume draft" : later ? "Resume review" : "Open review"}
          </Button>
          {!later && !draft && (
            <Button size="sm" variant="ghost" onClick={toggle}>
              Review later
            </Button>
          )}
        </div>
        {reviewDrawer}
      </section>
    );
  }

  if (later && !draft) {
    return (
      <section
        aria-label="Review"
        className="flex flex-wrap items-center justify-between gap-3 rounded-dex-group border border-orange/30 bg-orange-tint/25 px-4 py-3 text-sm"
      >
        <div className="min-w-0 flex-1 space-y-0.5">
          <p className="font-medium text-foreground">{kind}审阅已暂存</p>
          <p className="truncate text-xs text-muted-foreground">{r.gap}</p>
        </div>
        <Button size="sm" variant="outline" onClick={toggle}>
          Resume review
        </Button>
        {reviewDrawer}
      </section>
    );
  }

  return (
    <section
      aria-label="Review"
      className="min-w-0 overflow-hidden rounded-dex-group border-2 border-orange/40 bg-card text-sm shadow-sm wrap-anywhere"
    >
      <header className="flex flex-wrap items-center justify-between gap-1.5 border-b border-orange/25 bg-orange-tint/55 px-3.5 py-2 sm:gap-2 sm:px-5 sm:py-3">
        <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
          <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange-solid" />
          <h2 className="text-sm font-semibold text-foreground">{kind}审阅</h2>
          <span className="rounded-dex-row bg-card/80 px-2 py-0.5 font-mono text-dex-micro font-medium text-muted-foreground">
            第 {version} 版 · {r.items.length} 项改动
          </span>
        </div>
        <div className="flex items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="h-7 rounded-dex-row px-2 text-xs"
            onClick={() => openFullscreen()}
          >
            <Maximize2 className="size-3.5" />
            Full screen
          </Button>
          {!draft ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="h-7 rounded-dex-row px-2 text-xs"
              onClick={toggle}
            >
              Review later
            </Button>
          ) : null}
        </div>
      </header>

      {stale && (
        <p role="alert" className="border-b border-orange/25 bg-orange-tint/25 px-5 py-2 text-xs text-orange">
          Previous draft · review #{entry}. The task changed. This draft is read-only.
        </p>
      )}
      {send.isError && !stale && (
        <p role="alert" className="border-b border-orange/25 bg-orange-tint/25 px-5 py-2 text-xs text-orange">
          Check the latest timeline before retrying. Your draft is still here.
        </p>
      )}

      <div className="space-y-3 p-3.5 sm:space-y-4 sm:p-5">
        <p className="text-sm leading-snug font-semibold text-foreground sm:text-base">{r.summary}</p>

        <div className="flex items-start gap-2 rounded-r-dex-field border-l-3 border-orange-solid bg-orange-tint/35 px-3 py-2 text-xs leading-relaxed text-orange sm:gap-2.5 sm:px-3.5 sm:py-2.5 sm:text-sm">
          <CircleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
          <p className="min-w-0">
            <span className="font-semibold">{r.type === "diagnostic" ? "原目标" : "待确认 / 差异"} · </span>
            {r.gap}
          </p>
        </div>

        <div className="flex items-start gap-2 text-xs leading-relaxed text-foreground/90 sm:text-sm">
          <span className="mt-0.5 shrink-0 rounded-dex-row bg-muted px-1.5 py-0.5 text-xs font-medium text-foreground">
            下一步
          </span>
          <p className="min-w-0">{r.next}</p>
        </div>

        <div className="space-y-2.5 sm:space-y-3">
          {r.items.map((item) => {
            const itemDraft = items.find((x) => x.number === item.number);
            const itemOther = items.filter((x) => x.number !== item.number);
            const itemPrior = previous?.items.find((x) => x.number === item.number);
            const itemComments = comments.filter((c) => c.number === item.number);
            const editing = Boolean(editingItems[item.number] || itemDraft);

            return (
              <article
                key={item.number}
                className="space-y-2 rounded-dex-field border border-border bg-sidebar/55 p-3 sm:space-y-2.5 sm:p-3.5"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="flex min-w-0 flex-1 items-start gap-2">
                    <span className="mt-0.5 shrink-0 rounded-dex-row bg-foreground/8 px-1.5 py-0.5 font-mono text-xs font-semibold text-foreground">
                      {ordinal(item.number)}
                    </span>
                    <div className="min-w-0 space-y-0.5">
                      <h3 className="text-sm font-semibold text-foreground">{item.change}</h3>
                      {item.sample ? <p className="text-xs text-muted-foreground">{item.sample}</p> : null}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {itemDraft ? (
                      <span
                        className={cn(
                          "rounded-dex-row px-1.5 py-0.5 text-dex-micro font-medium",
                          itemDraft.action === "agree"
                            ? "bg-green-tint text-green"
                            : "bg-orange-tint text-orange",
                        )}
                      >
                        {itemDraft.action === "comment" ? "已写意见" : itemDraft.action}
                      </span>
                    ) : null}
                    {!editing ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="h-7 rounded-dex-row px-2 text-xs"
                        disabled={locked}
                        onClick={() => setEditingItems((prev) => ({ ...prev, [item.number]: true }))}
                      >
                        <MessageSquarePlus className="size-3.5" />
                        写意见
                      </Button>
                    ) : null}
                  </div>
                </div>

                {itemComments.map((c) => (
                  <blockquote
                    key={c.entryId}
                    className="border-l-2 border-border pl-2.5 text-xs leading-5 whitespace-pre-wrap text-muted-foreground"
                  >
                    上次意见 · {c.text} {c.owner} {c.resume}
                  </blockquote>
                ))}

                {item.before ? (
                  <div className="grid gap-2 md:grid-cols-2">
                    <div className="space-y-1 border-l-2 border-muted-foreground/40 pl-3">
                      <p className="text-dex-micro font-medium text-muted-foreground">修改前</p>
                      <p className="text-xs leading-relaxed whitespace-pre-wrap text-muted-foreground">
                        {item.before}
                      </p>
                    </div>
                    <div className="space-y-1 border-l-2 border-green-solid pl-3">
                      <p className="text-dex-micro font-medium text-green">修改后</p>
                      <p className="text-sm leading-relaxed whitespace-pre-wrap text-foreground">
                        {item.after}
                      </p>
                    </div>
                  </div>
                ) : (
                  <p className="text-sm leading-relaxed whitespace-pre-wrap text-foreground">{item.after}</p>
                )}

                <InlineItemEvidence
                  item={item}
                  prior={itemPrior}
                  onZoom={() => openFullscreen(item.number)}
                />

                {editing ? (
                  <fieldset
                    disabled={locked}
                    className="space-y-2 rounded-dex-row border border-border/70 bg-card p-2.5"
                  >
                    <Textarea
                      className="min-h-16 rounded-dex-row bg-popover py-2 text-sm"
                      aria-label={
                        itemDraft?.action === "defer"
                          ? `Dependency for item ${item.number}`
                          : `Feedback for item ${item.number}`
                      }
                      placeholder={
                        itemDraft?.action === "defer" ? "Dependency" : `对第 ${item.number} 项写意见…`
                      }
                      value={itemDraft?.text ?? ""}
                      onChange={(e) => {
                        const text = e.target.value;

                        if (itemDraft?.action === "defer") edit([...itemOther, { ...itemDraft, text }]);
                        else
                          edit(
                            text
                              ? [...itemOther, { number: item.number, action: "comment", text }]
                              : itemOther,
                          );
                      }}
                    />
                    {itemDraft?.action === "defer" ? (
                      <div className="grid gap-2 sm:grid-cols-2">
                        <Input
                          aria-label={`Owner for item ${item.number}`}
                          placeholder="Owner"
                          value={itemDraft.owner ?? ""}
                          onChange={(e) => edit([...itemOther, { ...itemDraft, owner: e.target.value }])}
                        />
                        <Input
                          aria-label={`Resume when for item ${item.number}`}
                          placeholder="Resume when…"
                          value={itemDraft.resume ?? ""}
                          onChange={(e) => edit([...itemOther, { ...itemDraft, resume: e.target.value }])}
                        />
                      </div>
                    ) : null}
                    <div className="flex flex-wrap items-center gap-1.5">
                      {(["agree", "defer"] as const).map((action) => (
                        <Button
                          key={action}
                          type="button"
                          size="xs"
                          variant={itemDraft?.action === action ? "secondary" : "ghost"}
                          disabled={locked || (!!itemDraft && itemDraft.action !== action)}
                          onClick={() =>
                            edit(itemDraft ? itemOther : [...itemOther, { number: item.number, action }])
                          }
                        >
                          {itemDraft?.action === action ? "Cancel " : ""}
                          {action === "agree" ? "Agree" : "Defer"}
                        </Button>
                      ))}
                      {!itemDraft ? (
                        <Button
                          type="button"
                          size="xs"
                          variant="ghost"
                          className="ml-auto text-muted-foreground"
                          onClick={() => setEditingItems((prev) => ({ ...prev, [item.number]: false }))}
                        >
                          收起
                        </Button>
                      ) : null}
                    </div>
                  </fieldset>
                ) : null}
              </article>
            );
          })}
        </div>

        <details className="space-y-2 border-t border-border/70 pt-3 text-xs leading-5 whitespace-pre-wrap text-muted-foreground">
          <summary className="cursor-pointer font-medium hover:text-foreground">验证记录与技术详情</summary>
          {r.details ? <p>{r.details}</p> : null}
          {r.items.map((i) =>
            i.sample ? (
              <p key={i.number}>
                {i.number}. {i.sample}
              </p>
            ) : null,
          )}
          {plan ? (
            <p>
              Reference plan · #{r.planEntryId} {plan.summary}
              {plan.items.map((i) => (
                <span className="block" key={i.number}>
                  {i.number}. {i.change}
                </span>
              ))}
            </p>
          ) : null}
        </details>
      </div>

      <footer className="border-t border-border bg-sidebar/70 px-3.5 py-2.5 sm:px-5 sm:py-3.5">
        {checking && !open ? (
          <div className="space-y-3">
            <div className="space-y-1">
              <p className="text-sm font-semibold text-foreground">
                {checking === "accept" ? `通过本次${kind}？` : `一次发送以下 ${items.length} 条意见？`}
              </p>
              {checking === "feedback" ? (
                <ul className="space-y-1 text-xs text-muted-foreground">
                  {items.map((i) => (
                    <li key={i.number} className="whitespace-pre-wrap">
                      {i.number}. {i.action} {i.text} {i.owner} {i.resume}
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-xs text-muted-foreground">
                  {r.type === "plan" ? "请在任务中单独回答方案问题。" : "通过只会结束任务。"}
                  合并、部署及其他外部操作需单独授权。
                </p>
              )}
            </div>
            <div className="flex flex-wrap items-center justify-end gap-2">
              <Button type="button" variant="outline" size="sm" onClick={back} disabled={send.isPending}>
                返回修改
              </Button>
              <Button
                type="button"
                variant="accent"
                size="sm"
                className="px-4 font-semibold"
                disabled={locked || (checking === "accept" ? !canAccept : incomplete)}
                onClick={() => send.mutate(checking === "accept")}
              >
                {checking === "accept" ? "确认通过" : "发送意见"}
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={locked || incomplete}
                onClick={() => {
                  if (items.length) setChecking("feedback");
                  else setEditingItems((prev) => ({ ...prev, [active.number]: true }));
                }}
              >
                请求修改{items.length ? ` · ${items.length}` : ""}
              </Button>
              {draft ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={send.isPending}
                  onClick={() => {
                    edit([]);
                    setEditingItems({});
                  }}
                >
                  Discard draft
                </Button>
              ) : null}
            </div>
            {r.type === "plan" ? (
              <span className="text-xs text-muted-foreground">请在上方问题卡片中回答方案问题</span>
            ) : (
              <Button
                type="button"
                variant="accent"
                size="sm"
                className="px-4 font-semibold"
                disabled={!canAccept || locked}
                onClick={() => {
                  if (!draft) {
                    setDraft({ entry, revision: task.revision, review: r, items });
                    onDirty(true);
                  }

                  setChecking("accept");
                }}
              >
                通过{r.type === "diagnostic" ? "诊断" : ""}
              </Button>
            )}
          </div>
        )}
      </footer>

      {reviewDrawer}
    </section>
  );
}
