# Install the OAR CLI

Use Node.js 24 or later on the selected Runner. Install the
[official OAR CLI](https://github.com/botiverse/oar/tree/main/packages/cli)
as the user who runs Dex or `dex-agent`.

```sh
npm install -g @botiverse/oar-cli
oar --version
```

In Dex, set **CLI command** to `oar` or its absolute path.

To try OAR in a terminal without a global installation, use `npx`.

```sh
npx @botiverse/oar-cli --version
```
