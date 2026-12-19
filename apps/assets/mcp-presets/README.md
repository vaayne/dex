# MCP preset icons

Some official presets in Web Integrations show a product icon. The icons live
in `apps/web/src/lib/mcp-presets.json`:

- `icons` maps a Simple Icons slug to the `d` value of the one `<path>` in
  that icon. All icons use the view box `0 0 24 24`.
- The optional `icon` field of a preset names one slug. A preset without
  `icon` shows the first letter of its title.

The Web UI draws the path inline in the current text color. It does not load
images, and the icon is not part of the preset draft or the saved server.

## Source

Each path is copied without change from `icons/<slug>.svg` in the
[Simple Icons](https://simpleicons.org/) npm package:

- Package: `simple-icons@16.39.0`
- Tarball: <https://registry.npmjs.org/simple-icons/-/simple-icons-16.39.0.tgz>
- Integrity: `sha512-LHSABBcOUtTnBTclT0cNigYQkcYrJQONMD3E3FTIfkg3i2BOH7y8U8dYJapwxODMLgK5QRNlmKGzLZF1gLE6mQ==`
- Upstream commit: [`43ae128`](https://github.com/simple-icons/simple-icons/tree/43ae128a54f326a1f3a5dd64e0b2a18ce14b5e48)
- License: [CC0 1.0 Universal](LICENSE), an exact copy of `LICENSE.md` in the
  package

To check a path, download the tarball, check the integrity, and compare the
`d` value in `package/icons/<slug>.svg` with the value in `icons`.

In `package/data/simple-icons.json`, no icon used here has a `license` entry.
The Simple Icons
[disclaimer](https://github.com/simple-icons/simple-icons/blob/43ae128a54f326a1f3a5dd64e0b2a18ce14b5e48/DISCLAIMER.md)
states that this does not prove that an icon is CC0. Read the `guidelines`
link of an icon in that file before you change how the icon appears.

Add an icon only when Simple Icons has an icon for that product. Do not use a
company icon for a different product of that company. Two presets can share
one slug only for the same product: `cloudflare-docs` is the documentation of
Cloudflare, so it uses `cloudflare`.

## Trademarks

The product names and icons are trademarks of their owners. Dex uses them only
to identify the service that a preset connects to. This use does not mean that
an owner endorses, sponsors, or is affiliated with Dex. CC0 does not waive
trademark rights (section 4.1 of the license).

## Brand colors

The Web UI also uses the official `hex` brand colors from the locked `simple-icons@16.39.0` metadata. Colors are applied as inline SVG styles. Values below 3:1 contrast against the dark surface `#191919` remain `currentColor`, so black and deep-brand icons stay visible in dark mode.
