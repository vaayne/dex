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
   - `kind=http_status status=401`: rejected either by a reverse proxy / auth
     gateway in front of Dex, or by Dex when the request lacks an active turn
     grant (missing bearer, revoked token, or canceled turn). Check Dex server
     logs for `reject CLI MCP request` to tell whether the request reached Dex.
   - `kind=transport_error`: the bridge lost the TCP/TLS connection or received
     an invalid HTTP response.
     Neither log prints tokens, URLs, untrusted methods, or response bodies.
3. Recovery depends on when the failure occurred:
   - **Warm handle reopens on next turn (startup failure or Stop)**: If MCP
     initialization or the first `tools/list` fails (including when a proxy
     drops an upstream `initialize` or `tools/list` response before it reaches
     the client), Dex evicts the warm handle at turn end while keeping the
     saved external session ID. Session Stop also evicts the warm handle (or
     prevents an in-flight handle from returning to the idle pool). After the
     proxy or network recovers, the next message opens a fresh handle with
     `resume` and a new turn token, restoring Dex tools while preserving
     history without restarting Dex or clearing the session.
   - **Bridge stays alive (post-initialization transient failure)**: If MCP
     already initialized and a later request hits an empty HTTP 200, HTTP 401,
     or transport error, `cli-mcp-bridge` returns a JSON-RPC error for that
     request without replaying it and stays alive; once the link recovers,
     subsequent requests on the same warm handle succeed directly.
