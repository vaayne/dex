import { useContext, useState, useSyncExternalStore } from "react";
import { ArtifactPreviewVisibility } from "../lib/native-host";
import { useBlocker } from "@tanstack/react-router";
import { useQueryClient, useMutation, useQuery } from "@tanstack/react-query";
import type { TaskSummary, TaskEntry, TaskFeedbackItem, TaskReview } from "../api/generated/types.gen";
import { createTaskEntry, updateTask } from "../api/generated/sdk.gen";
import { listArtifactVersionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { invalidateTasks } from "../lib/change-stream";
import { Button } from "./ui/button";
import { Textarea } from "./ui/textarea";
import { Input } from "./ui/input";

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

function Evidence({ url }: { url: string }) {
  const [, , , id, , n] = url.split("#")[0].split("/");
  const visible = useContext(ArtifactPreviewVisibility);

  const { data, isError } = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: id } }),
    enabled: visible,
  });

  if (!visible) return null;
  const v = data?.versions.find((x) => x.version === Number(n));

  if (!v)
    return (
      <span className="text-muted-foreground">
        {isError || data ? "Evidence unavailable" : "Checking evidence…"}
      </span>
    );

  return (
    <a className="block underline" target="_blank" rel="noreferrer" href={url}>
      {v.mimeType.startsWith("image/") ? (
        <img className="my-1 max-h-64 max-w-full object-contain" src={url} alt={v.fileName} />
      ) : null}
      {v.fileName} · v{n} · View history unknown
    </a>
  );
}

type Draft = { entry: number; revision: number; review: TaskReview; items: TaskFeedbackItem[] };

export function ReviewPanel({
  task,
  entries,
  onDirty,
}: {
  task: TaskSummary;
  entries: TaskEntry[];
  onDirty: (dirty: boolean) => void;
}) {
  const client = useQueryClient();
  const { later, toggle } = useLater(task);
  const [draft, setDraft] = useState<Draft>();
  const [checking, setChecking] = useState(false);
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
    setChecking(false);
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
    onSuccess: () => edit([]),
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

  const ordered = r.items.toSorted(
    (a, b) =>
      Number(comments.some((c) => c.number === b.number)) -
      Number(comments.some((c) => c.number === a.number)),
  );

  return (
    <section aria-label="Review" className="min-w-0 space-y-3 text-sm wrap-anywhere">
      {stale && (
        <p role="alert" className="font-medium text-orange">
          Previous draft · review #{entry}. The task changed. This draft is read-only.
        </p>
      )}
      {draft ? <ReviewText review={r} /> : <ReviewSummary task={task} />}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs text-muted-foreground">
          {r.type === "plan" ? "Answer the plan question separately." : "Acceptance only closes this task."}{" "}
          External actions need separate permission.
        </span>
        <Button variant="ghost" size="xs" disabled={!!draft} onClick={toggle}>
          {later ? "Resume review" : "Review later"}
        </Button>
      </div>
      {(!later || draft) && (
        <>
          {plan ? (
            <details>
              <summary>Reference plan · #{r.planEntryId}</summary>
              {plan.summary}
              {plan.items.map((i) => (
                <p key={i.number}>
                  {i.number}. {i.change}
                </p>
              ))}
            </details>
          ) : null}
          {comments.map((c) => (
            <blockquote
              key={`${c.entryId}-${c.number}`}
              className="whitespace-pre-wrap rounded-md bg-muted p-2"
            >
              Previous · #{c.number} · {c.action} {c.text} {c.owner} {c.resume}
            </blockquote>
          ))}
          {ordered.map((i) => {
            const current = items.find((x) => x.number === i.number);
            const prior = previous?.items.find((x) => x.number === i.number);
            const other = items.filter((x) => x.number !== i.number);
            const set = (change: TaskFeedbackItem) => edit([...other, change]);
            const explicit = i.before !== undefined || i.beforeUrl !== undefined;
            const before = explicit ? i.before : prior?.after;
            const beforeUrl = explicit ? i.beforeUrl : prior?.afterUrl;

            return (
              <details
                key={i.number}
                className="border-t pt-3"
                open={
                  !prior ||
                  prior.change !== i.change ||
                  prior.sample !== i.sample ||
                  prior.before !== i.before ||
                  prior.beforeUrl !== i.beforeUrl ||
                  prior.after !== i.after ||
                  prior.afterUrl !== i.afterUrl ||
                  comments.some((x) => x.number === i.number)
                }
              >
                <summary className="cursor-pointer font-medium">
                  {i.number}. {i.change}
                </summary>
                <p className="my-1 text-xs text-muted-foreground">{i.sample}</p>
                <div className="grid grid-cols-2 gap-2">
                  <div>
                    <p className="text-xs text-muted-foreground">Before</p>
                    {before ?? (beforeUrl ? "" : "No baseline")}
                    {beforeUrl ? <Evidence url={beforeUrl} /> : null}
                  </div>
                  <div>
                    <p className="text-xs text-muted-foreground">Now</p>
                    {i.after}
                    {i.afterUrl ? <Evidence url={i.afterUrl} /> : null}
                  </div>
                </div>
                <div className="my-2 flex flex-wrap gap-2">
                  {(["agree", "comment", "defer"] as const).map((action) => (
                    <Button
                      key={action}
                      size="sm"
                      variant={current?.action === action ? "default" : "outline"}
                      disabled={stale || send.isPending}
                      aria-pressed={current?.action === action}
                      onClick={() =>
                        current?.action === action ? edit(other) : set({ number: i.number, action })
                      }
                    >
                      {action === "agree" ? "Agree" : action === "comment" ? "Comment" : "Defer"}
                    </Button>
                  ))}
                </div>
                {current && current.action !== "agree" ? (
                  <fieldset disabled={stale || send.isPending} className="space-y-2">
                    <Textarea
                      aria-label={current.action === "defer" ? "Dependency" : "Feedback"}
                      placeholder={current.action === "defer" ? "Dependency" : "What needs to change?"}
                      value={current.text ?? ""}
                      onChange={(e) => set({ ...current, text: e.target.value })}
                    />
                    {current.action === "defer" && (
                      <>
                        <Input
                          aria-label="Owner"
                          placeholder="Owner"
                          value={current.owner ?? ""}
                          onChange={(e) => set({ ...current, owner: e.target.value })}
                        />
                        <Input
                          aria-label="Resume when"
                          placeholder="Resume when…"
                          value={current.resume ?? ""}
                          onChange={(e) => set({ ...current, resume: e.target.value })}
                        />
                      </>
                    )}
                  </fieldset>
                ) : null}
              </details>
            );
          })}
          {r.details ? (
            <details>
              <summary>Technical details</summary>
              <p className="whitespace-pre-wrap">{r.details}</p>
            </details>
          ) : null}
          {!stale && send.isError ? (
            <p role="alert">Check the latest timeline before retrying. Your draft is still here.</p>
          ) : null}
          {checking &&
            items.map((x) => (
              <p key={x.number}>
                #{x.number} · {x.action} {x.text} {x.owner} {x.resume}
              </p>
            ))}
          <div className="flex flex-wrap gap-2">
            {changes ? (
              <Button
                disabled={incomplete || stale || send.isPending}
                onClick={() => (checking ? send.mutate(false) : setChecking(true))}
              >
                {checking ? "Send feedback" : "Check feedback"} · {items.length}
              </Button>
            ) : canAccept ? (
              <Button disabled={stale || send.isPending} onClick={() => send.mutate(true)}>
                Accept and close
              </Button>
            ) : null}
            {draft ? (
              <Button variant="ghost" disabled={send.isPending} onClick={() => edit([])}>
                Discard draft
              </Button>
            ) : null}
          </div>
        </>
      )}
    </section>
  );
}
