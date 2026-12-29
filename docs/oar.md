# Set up OAR CLI providers

Dex and `dex-agent` bundle the `dex-oar` runtime daemon (built on
[`@botiverse/oar`](https://github.com/botiverse/oar)). You do not need to
install `@botiverse/oar-cli` globally.

Install **Node.js 24 or newer** for the user account that runs Dex or
`dex-agent` on the selected Runner, then verify the version:

```sh
node --version
```

In Dex, **Settings → Providers → Add provider → CLI** uses the bundled
`dex-oar` runtime daemon for all CLI providers. Use **Manual setup** only if
you need to enter a runtime ID directly.

To run vendor commands or troubleshoot in a terminal on a Runner without a
global installation, use `npx`:

```sh
npx -y @botiverse/oar-cli installation codex --json
npx -y @botiverse/oar-cli account login codex
```

## Troubleshoot missing Dex MCP tools

If a CLI session chats normally but reports no Dex tools:

1. Check the reverse proxy route for `/api/cli/mcp` and `/machine/{id}/mcp`.
   A mismatched `Host` header (for example, in Caddy) can return an empty HTTP
   200 response instead of forwarding to Dex. Keep the `Authorization` header
   intact and do not log it.
2. Inspect bridge stderr logs (`dex cli-mcp-bridge: phase=... kind=... status=...`)
   and Dex server logs (`reject CLI MCP request`, `evict OAR session without healthy MCP bridge`).
   - `phase=initialization kind=empty_response status=200`: the proxy or upstream
     returned an empty HTTP 200 during MCP startup.
   - `kind=http_status status=401`: the request reached Dex without an active
     turn grant (missing bearer, revoked token, or canceled turn).
   - `kind=transport_error`: the bridge lost the TCP/TLS connection to Dex.
     Neither log prints tokens, URLs, or response bodies.
3. After you fix the proxy or network, send the next message in the same
   session. Dex evicts unhealthy warm handles automatically at turn end (and on
   Session Stop), opens a fresh handle with `resume` and a new turn token, and
   restores Dex tools while preserving session history. You do not need to
   restart Dex or clear the session.
