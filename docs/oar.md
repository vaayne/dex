# Set up OAR CLI providers

Dex and `dex-agent` bundle the `dex-oar` runtime daemon (built on
[`@botiverse/oar`](https://github.com/botiverse/oar)). You do not need to
install `@botiverse/oar-cli` globally.

Install **Node.js 24 or newer** for the user account that runs Dex or
`dex-agent` on the selected Runner, then verify the version:

```sh
node --version
```

In Dex, **Settings → Providers → Add provider → CLI** uses `dex-oar` by
default. Existing providers configured with `oar` or an empty command also
use `dex-oar` automatically. Use **Manual setup** only if you need to point
**CLI command** to an absolute path for a custom executable.

To run vendor commands or troubleshoot in a terminal on a Runner without a
global installation, use `npx`:

```sh
npx -y @botiverse/oar-cli installation codex --json
npx -y @botiverse/oar-cli account login codex
```
