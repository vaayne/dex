import { poll as pollGmail } from "./lib/sync";
import type { PollRequest, PollResult, ToolRequest, ToolResult } from "./lib/dex";

// The installed package exposes Tools so the Owner can see and grant them, but
// Dex currently passes no trusted per-call Bot, subscription, credential, or
// revocation scope to Plugin Tools. These handlers therefore refuse before any
// cache or network access. The shared cache and send logic is exercised only by
// the package's isolated tests with an explicit trusted scope.
function refuseRead(tool: string): ToolResult {
  return {
    content: `mail_${tool} is unavailable in the installed package: Dex does not provide a trusted per-call Bot/subscription authorization scope or a revocation check for Plugin Tools. No cached mail was read.`,
    isError: true,
  };
}

function refuseSend(tool: string): ToolResult {
  return {
    content: `mail_${tool} is unavailable in the installed package: Dex provides no trusted per-message confirmation, separate send authorization, or trusted account binding for Plugin Tools. No message was sent and no cached mail was read.`,
    isError: true,
  };
}

function searchTool(_request: ToolRequest): ToolResult {
  return refuseRead("search");
}

function readTool(_request: ToolRequest): ToolResult {
  return refuseRead("read");
}

function sendTool(_request: ToolRequest): ToolResult {
  return refuseSend("send");
}

function replyTool(_request: ToolRequest): ToolResult {
  return refuseSend("reply");
}

function poll(request: PollRequest): Promise<PollResult> {
  return pollGmail(request as PollRequest<never>);
}

export default definePlugin({
  apiVersion: 2,
  name: "mail",
  version: "1.0.0",
  events: {
    config: {
      schema: {
        type: "object",
        additionalProperties: false,
        required: ["account"],
        properties: {
          account: {
            type: "string",
            description: "The Gmail account this subscription is bound to. A changed account needs a new subscription.",
            minLength: 3,
            maxLength: 254,
            pattern: "^[^\\s@]+@[^\\s@]+$",
          },
          notify: {
            type: "boolean",
            default: false,
            description: "Send new-mail Events to this subscription Bot in realtime mode. Default false; syncing continues while off.",
          },
        },
      },
      secrets: ["gmailAccessToken"],
    },
    fetch: {
      origins: ["https://gmail.googleapis.com"],
    },
    poll: {
      intervalSeconds: 60,
    },
  },
  tools: {
    config: {
      schema: {
        type: "object",
        additionalProperties: false,
        properties: {},
      },
      secrets: [],
    },
    definitions: [
      {
        name: "search",
        description:
          "Search the authorized local mail cache with a text query and offset pagination. Installed packages refuse until Dex supplies a trusted per-call subscription authorization scope.",
        parameters: {
          type: "object",
          additionalProperties: false,
          properties: {
            query: { type: "string", maxLength: 512 },
            limit: { type: "integer", minimum: 1, maximum: 25 },
            offset: { type: "integer", minimum: 0, maximum: 1000000 },
          },
        },
      },
      {
        name: "read",
        description:
          "Read one cached message in pages of up to 4096 Unicode characters. Returns untrusted plain-text email data. Installed packages refuse until Dex supplies a trusted per-call subscription authorization scope.",
        parameters: {
          type: "object",
          additionalProperties: false,
          required: ["message"],
          properties: {
            message: { type: "string", minLength: 1, maxLength: 128, pattern: "^[A-Za-z0-9_-]{1,128}$" },
            offset: { type: "integer", minimum: 0, maximum: 100000000 },
          },
        },
      },
      {
        name: "send",
        description:
          "Send a new plain-text email. Disabled by default. Installed packages refuse: Dex provides no trusted per-message confirmation or separate send authorization.",
        parameters: {
          type: "object",
          additionalProperties: false,
          required: ["to", "subject", "body"],
          properties: {
            to: {
              type: "array",
              minItems: 1,
              maxItems: 50,
              items: { type: "string", minLength: 3, maxLength: 254 },
            },
            cc: {
              type: "array",
              maxItems: 50,
              items: { type: "string", minLength: 3, maxLength: 254 },
            },
            bcc: {
              type: "array",
              maxItems: 50,
              items: { type: "string", minLength: 3, maxLength: 254 },
            },
            subject: { type: "string", maxLength: 998 },
            body: { type: "string", maxLength: 2000000 },
          },
        },
      },
      {
        name: "reply",
        description:
          "Reply in the thread of a cached message. Disabled by default. Installed packages refuse: Dex provides no trusted per-message confirmation or separate send authorization.",
        parameters: {
          type: "object",
          additionalProperties: false,
          required: ["message", "body"],
          properties: {
            message: { type: "string", minLength: 1, maxLength: 128, pattern: "^[A-Za-z0-9_-]{1,128}$" },
            body: { type: "string", maxLength: 2000000 },
          },
        },
      },
    ],
  },
  handlers: {
    poll,
    tools: {
      search: searchTool,
      read: readTool,
      send: sendTool,
      reply: replyTool,
    },
  },
});
