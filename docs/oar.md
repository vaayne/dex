# Install the OAR CLI

Use Node.js 24 or later on the selected Runner. Install the
[official OAR CLI](https://github.com/botiverse/oar/tree/main/packages/cli)
as the user who runs Dex or `dex-agent`.

```sh
npm install -g @botiverse/oar-cli
oar --version
```

In Dex, set **CLI command** to `oar` or its absolute path.

Dex reads the OAR installation capability report before session actions. The published OAR CLI currently does not advertise `manualCompaction`, so Dex keeps `/compact` safe by returning an explicit unsupported-runtime error. Dex does not send `/compact` as ordinary user text because that would leave the external session state and transcript boundary unverified. A runtime that advertises `manualCompaction` can be enabled in a follow-up change that invokes the native operation on the same resumed session and records its boundary.

To try OAR in a terminal without a global installation, use `npx`.

```sh
npx @botiverse/oar-cli --version
```
