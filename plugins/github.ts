import type { PollRequest, PollResult, EventDelivery, WebhookRequest, WebhookResult } from "./sdk";

// Review requests, reviews, and check suites of one repository. Webhooks and polls give a review the same
// change key, so Dex records it once.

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
type ReviewRequest = {
  pull_request?: { number?: number; head?: { sha?: string }; html_url?: string; updated_at?: string };
  requested_reviewer?: { id?: number; login?: string } | null;
  requested_team?: { id?: number; slug?: string } | null;
};

const maxSummary = 2000;

const reply = (status: number, body?: string): WebhookResult => ({ response: { status, body }, events: [] });
const same = (a: unknown, b: string) => typeof a === "string" && a.toLowerCase() === b.toLowerCase();
const clip = (text: string) => [...text].slice(0, maxSummary).join("");
const https = (url: unknown) => (typeof url === "string" && url.startsWith("https://") ? url : undefined);

function review(pull: number, item: Review): EventDelivery | undefined {
  const state = item.state?.toLowerCase();
  // A list can contain pending and dismissed reviews. Neither is a submitted review.
  if (state !== "approved" && state !== "changes_requested" && state !== "commented") return;
  if (!Number.isSafeInteger(item.id) || item.id <= 0 || !item.submitted_at) return;
  const login = item.user?.login ?? "";
  const association = item.author_association || "NONE";
  return {
    type: "review.submitted",
    changeKey: `review:${item.id}`,
    objects: [{ type: "pull_request", key: String(pull) }],
    revision: item.commit_id || undefined,
    summary: clip(`GitHub review: ${state}` + (item.body ? `\n\n${item.body}` : "")),
    url: https(item.html_url),
    occurredAt: item.submitted_at,
    author: { login, association },
  };
}

function reviewRequested(payload: ReviewRequest, delivery: string): EventDelivery | undefined {
  const pull = payload.pull_request;
  const number = pull?.number ?? 0;
  const revision = pull?.head?.sha;
  const occurredAt = pull?.updated_at;
  const team = payload.requested_team;
  const reviewer = payload.requested_reviewer;
  const targetId = (team ? team.id : reviewer?.id) ?? 0;
  if (!Number.isSafeInteger(number) || number < 1 || typeof revision !== "string" || !/^[0-9a-f]{40}$/i.test(revision)) return;
  if (typeof occurredAt !== "string" || !(Date.parse(occurredAt) > 0) || !Number.isSafeInteger(targetId) || targetId < 1) return;

  const targetKind = team ? "team" : "user";
  const name = team ? team.slug : reviewer?.login;
  return {
    type: "pull_request.review_requested",
    changeKey: `review_requested:${number}:${revision}:${targetKind}:${targetId}:${delivery}`,
    objects: [{ type: "pull_request", key: String(number) }],
    revision,
    title: `Review requested for PR #${number}`,
    summary: typeof name === "string" && name ? clip(`Requested ${targetKind}: ${name}`) : undefined,
    url: https(pull?.html_url),
    occurredAt,
  };
}

async function webhook(request: WebhookRequest): Promise<WebhookResult> {
  const config = request.config as Config;
  const credential = request.credentials.webhookSecret;
  const delivery = request.headers["x-github-delivery"]?.[0];
  const kind = request.headers["x-github-event"]?.[0];
  const signature = request.headers["x-hub-signature-256"]?.[0];
  if (!credential || !signature || !/^sha256=[0-9a-f]{64}$/i.test(signature)) return reply(401, "invalid signature");
  if (!(await dex.verifyHmac({ credential, base64: request.bodyBase64, signature }))) return reply(401, "invalid signature");
  if (!delivery || delivery.length > 200 || delivery.trim() !== delivery || !kind) return reply(400, "invalid delivery");

  let payload: any;
  try {
    payload = JSON.parse(request.body ?? "");
  } catch {
    return reply(400, "invalid delivery");
  }
  if (kind === "pull_request" && payload?.action !== "review_requested") return reply(204);
  if (kind !== "pull_request" && kind !== "pull_request_review" && kind !== "check_suite") return reply(204);
  if (!same(payload?.repository?.full_name, config.repository)) return reply(400, "wrong repository");
  const receiptKey = `webhook:${delivery}`;

  if (kind === "pull_request") {
    const event = reviewRequested(payload, delivery);
    return event ? { response: { status: 204 }, receiptKey, events: [event] } : reply(400, "invalid review request");
  }
  if (kind === "pull_request_review" && payload.action === "submitted") {
    const pull = payload.pull_request?.number;
    const event = Number.isSafeInteger(pull) && pull > 0 ? review(pull, payload.review ?? {}) : undefined;
    return event ? { response: { status: 204 }, receiptKey, events: [event] } : reply(204);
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
      receiptKey,
      events: [{
        type: suite.conclusion === "success" ? "check_suite.passed" : "check_suite.completed",
        // A rerun completes the same suite again, so the completion time is part of the key.
        changeKey: `check_suite:${suite.id}:${updated}`,
        objects: [...new Set(pulls)].slice(0, 16).map((pull) => ({ type: "pull_request", key: String(pull) })),
        revision: head || undefined,
        summary: `GitHub checks: ${app} ${suite.conclusion || "no conclusion"}`,
        url: repo && head ? `${repo}/commit/${head}/checks` : undefined,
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
  const credential = request.credentials.token;
  if (!credential || !pulls.length) return { events: [], cursor: null };
  let { pull, page } = request.cursor ?? { pull: 0, page: 1 };
  if (!Number.isSafeInteger(pull) || pull < 0 || pull >= pulls.length || !Number.isSafeInteger(page) || page < 1) {
    pull = 0;
    page = 1;
  }
  const number = pulls[pull];
  const res = await dex.fetch({
    url: `https://api.github.com/repos/${config.repository}/pulls/${number}/reviews?per_page=100&page=${page}`,
    method: "GET",
    credential,
    headers: {
      accept: "application/vnd.github+json",
      "x-github-api-version": "2022-11-28",
    },
  });
  if (res.status !== 200) throw new Error(`GitHub API status ${res.status}`);
  const items: Review[] = JSON.parse(res.body);
  if (!Array.isArray(items)) throw new Error("GitHub returned no review list");
  const events = items.flatMap((item) => review(number, item) ?? []);
  if (res.headers.link?.some((link) => link.includes('rel="next"'))) {
    return { events, cursor: { pull, page: page + 1 }, again: true };
  }
  if (pull + 1 < pulls.length) return { events, cursor: { pull: pull + 1, page: 1 }, again: true };
  return { events, cursor: null };
}

export default definePlugin({
  "apiVersion": 2,
  "name": "github",
  "version": "2.0.0",
  "events": {
    "config": {
      "schema": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "repository"
        ],
        "properties": {
          "repository": {
            "type": "string",
            "description": "The repository as owner/name.",
            "pattern": "^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$"
          },
          "pulls": {
            "type": "array",
            "description": "PR numbers to poll for reviews.",
            "items": {
              "type": "integer",
              "minimum": 1
            },
            "maxItems": 50,
            "uniqueItems": true
          }
        }
      },
      "secrets": [
        "webhookSecret",
        "token"
      ]
    },
    "fetch": {
      "origins": [
        "https://api.github.com"
      ]
    },
    "webhook": {
      "maxBody": 1048576
    },
    "poll": {
      "intervalSeconds": 60
    }
  },
  handlers: { webhook, poll }
});
