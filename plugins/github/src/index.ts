import type { PollRequest, PollResult, ToolRequest, ToolResult, TriggerEvent, WebhookRequest, WebhookResult } from "../../sdk";

// Pull request heads, reviews, and check suites of one repository. The webhook and the poll give a review the same
// change key, so Dex records it once. The comment tool writes to the same repository.

type Config = { repository: string; pulls?: number[] };
type Cursor = { pull: number; page: number };
type Review = {
  id: number;
  user?: { login?: string } | null;
  author_association?: string;
  state?: string;
  body?: string | null;
  commit_id?: string;
  submitted_at?: string | null;
  html_url?: string;
};

const maxContent = 32000;
const trusted = ["OWNER", "MEMBER", "COLLABORATOR"];

const reply = (status: number, body?: string): WebhookResult => ({ response: { status, body }, events: [] });
const same = (a: unknown, b: string) => typeof a === "string" && a.toLowerCase() === b.toLowerCase();
const clip = (text: string) => [...text].slice(0, maxContent).join("");
const https = (url: unknown) => (typeof url === "string" && url.startsWith("https://") ? url : undefined);

function review(pull: number, item: Review, id: string): TriggerEvent | undefined {
  const state = item.state?.toLowerCase();
  // A list can contain pending and dismissed reviews. Neither is a submitted review.
  if (state !== "approved" && state !== "changes_requested" && state !== "commented") return;
  if (!Number.isSafeInteger(item.id) || item.id <= 0 || !item.submitted_at) return;
  const login = item.user?.login ?? "";
  const association = item.author_association || "NONE";
  return {
    id,
    type: "review.submitted",
    changeKey: `review:${item.id}`,
    objects: [{ type: "pull_request", key: String(pull) }],
    revision: item.commit_id || undefined,
    content: clip(`GitHub review: ${state}` + (item.body ? `\n\n${item.body}` : "")),
    sourceUrl: https(item.html_url),
    occurredAt: item.submitted_at,
    author: { login, association },
    // Only a known collaborator can resolve a wait or reach Board.
    ...(login && trusted.includes(association) ? {} : { may: [] }),
  };
}

async function webhook(request: WebhookRequest): Promise<WebhookResult> {
  const config = request.config as Config;
  const key = request.secrets.webhookSecret;
  const delivery = request.headers["x-github-delivery"]?.[0];
  const kind = request.headers["x-github-event"]?.[0];
  const signature = request.headers["x-hub-signature-256"]?.[0];
  if (!key || !signature || !/^sha256=[0-9a-f]{64}$/i.test(signature)) return reply(401, "invalid signature");
  const digest = await dex.hmacSha256({ key, base64: request.bodyBase64 });
  if (!(await dex.timingSafeEqual({ a: digest, b: signature.slice(7).toLowerCase() }))) return reply(401, "invalid signature");
  if (!delivery || delivery.length > 200 || delivery.trim() !== delivery || !kind) return reply(400, "invalid delivery");

  let payload: any;
  try {
    payload = JSON.parse(request.body ?? "");
  } catch {
    return reply(400, "invalid delivery");
  }
  if (kind !== "pull_request" && kind !== "pull_request_review" && kind !== "check_suite") return reply(204);
  if (!same(payload?.repository?.full_name, config.repository)) return reply(400, "wrong repository");
  const id = `webhook:${delivery}`;

  if (kind === "pull_request" && ["opened", "reopened", "synchronize"].includes(payload.action)) {
    const pull = payload.pull_request;
    const number = pull?.number;
    const head = pull?.head?.sha;
    const at = pull?.updated_at;
    if (!Number.isSafeInteger(number) || number <= 0 || typeof head !== "string" || !/^[a-f0-9]{40}$/i.test(head) ||
        typeof at !== "string" || !Number.isFinite(Date.parse(at))) return reply(400, "invalid pull request snapshot");
    // Only this signed pull request state event can attest the current head. A review's
    // commit_id and a suite's head_sha identify where work happened, not the current head.
    return { response: { status: 204 }, events: [{
      id,
      type: "pull_request.head",
      objects: [{ type: "pull_request", key: String(number) }],
      revision: head,
      occurredAt: at,
      headObservedAt: at,
      content: `GitHub pull request head: ${head}`,
      sourceUrl: https(pull.html_url),
    }] };
  }
  if (kind === "pull_request_review" && payload.action === "submitted") {
    const pull = payload.pull_request?.number;
    const event = Number.isSafeInteger(pull) && pull > 0 ? review(pull, payload.review ?? {}, id) : undefined;
    return event ? { response: { status: 204 }, events: [event] } : reply(204);
  }
  if (kind === "check_suite" && payload.action === "completed") {
    const suite = payload.check_suite ?? {};
    const updated = Date.parse(suite.updated_at);
    if (!Number.isSafeInteger(suite.id) || suite.id <= 0 || !Number.isFinite(updated)) return reply(400, "invalid delivery");
    const pulls: number[] = (suite.pull_requests ?? [])
      // A suite can list a PR of another repository that uses the same commit.
      .filter((pull: any) => Number.isSafeInteger(pull?.number) && pull.number > 0 && pull.base?.repo?.id === payload.repository.id)
      .map((pull: any) => pull.number);
    // GitHub lists no PR for a branch in a fork, so Dex cannot route that suite.
    if (!pulls.length) return reply(204);
    const app = suite.app?.slug || "unknown app";
    const head = typeof suite.head_sha === "string" ? suite.head_sha : "";
    const repo = https(payload.repository.html_url);
    return {
      response: { status: 204 },
      events: [{
        id,
        type: "check_suite.completed",
        // A rerun completes the same suite again, so the completion time is part of the key.
        changeKey: `check_suite:${suite.id}:${updated}`,
        objects: [...new Set(pulls)].slice(0, 16).map((pull) => ({ type: "pull_request", key: String(pull) })),
        revision: head || undefined,
        content: `GitHub checks: ${app} ${suite.conclusion || "no conclusion"}`,
        sourceUrl: repo && head ? `${repo}/commit/${head}/checks` : undefined,
        occurredAt: suite.updated_at,
        author: { login: suite.app?.slug ?? "", association: "APP" },
      }],
    };
  }
  return reply(204);
}

// The cursor names the next PR index and page. It wraps to the first PR after the last page.
async function poll(request: PollRequest<Cursor>): Promise<PollResult<Cursor>> {
  const config = request.config as Config;
  const pulls = config.pulls ?? [];
  const token = request.secrets.token;
  if (!token || !pulls.length) return { events: [], cursor: null };
  let { pull, page } = request.cursor ?? { pull: 0, page: 1 };
  if (!Number.isSafeInteger(pull) || pull < 0 || pull >= pulls.length || !Number.isSafeInteger(page) || page < 1) {
    pull = 0;
    page = 1;
  }
  const number = pulls[pull];
  const res = await dex.fetch({
    url: `https://api.github.com/repos/${config.repository}/pulls/${number}/reviews?per_page=100&page=${page}`,
    headers: {
      accept: "application/vnd.github+json",
      authorization: `Bearer ${token}`,
      "x-github-api-version": "2022-11-28",
    },
  });
  if (res.status !== 200) throw new Error(`GitHub API status ${res.status}`);
  const items: Review[] = JSON.parse(res.body);
  if (!Array.isArray(items)) throw new Error("GitHub returned no review list");
  const events = items.flatMap((item) => review(number, item, `pull:review:${item.id}`) ?? []);
  if (res.headers.link?.some((link) => link.includes('rel="next"'))) {
    return { events, cursor: { pull, page: page + 1 }, again: true };
  }
  if (pull + 1 < pulls.length) return { events, cursor: { pull: pull + 1, page: 1 }, again: true };
  return { events, cursor: null };
}

type CommentArgs = { pull: number; body: string; taskId?: string };

// The repository and the token come from the Source. The model chooses only the PR and the text.
async function comment(request: ToolRequest<CommentArgs>): Promise<ToolResult> {
  const config = request.config as Config;
  const { pull, body, taskId } = request.args;
  const token = request.secrets.token;
  if (!Number.isSafeInteger(pull) || pull < 1 || typeof body !== "string" || !body) {
    return { content: "Give a PR number and a comment body. Nothing ran.", isError: true };
  }
  if (!token) return { content: "The Source has no GitHub token. Nothing ran.", isError: true };
  const res = await dex.fetch({
    url: `https://api.github.com/repos/${config.repository}/issues/${pull}/comments`,
    method: "POST",
    headers: {
      accept: "application/vnd.github+json",
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-github-api-version": "2022-11-28",
    },
    body: JSON.stringify({ body }),
  });
  if (res.status !== 201) return { content: `GitHub API status ${res.status}. The comment was not created.`, isError: true };
  let url: string | undefined;
  try {
    url = https(JSON.parse(res.body)?.html_url);
  } catch {
    // GitHub created the comment. A missing URL does not change that.
  }
  return {
    content: `Commented on PR #${pull}` + (url ? `: ${url}` : "."),
    links: taskId
      ? [{ taskId, sourceId: request.sourceId, object: { type: "pull_request", key: String(pull) } }]
      : [],
  };
}

globalThis.dexPlugin = { webhook, poll, tools: { comment } };
