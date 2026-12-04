# MCP preset icons

The MCP servers directory in Web Integrations shows these icons for some
official presets. `presetIcons` in `apps/web/src/routes/integration-catalogs.tsx`
maps a preset ID to one file here. A preset without an entry shows the first
letter of its title.

## Source

Each SVG is an unchanged copy of `icons/<slug>.svg` from the
[Simple Icons](https://simpleicons.org/) npm package:

- Package: `simple-icons@16.39.0`
- Tarball: <https://registry.npmjs.org/simple-icons/-/simple-icons-16.39.0.tgz>
- Integrity: `sha512-LHSABBcOUtTnBTclT0cNigYQkcYrJQONMD3E3FTIfkg3i2BOH7y8U8dYJapwxODMLgK5QRNlmKGzLZF1gLE6mQ==`
- Upstream commit: [`43ae128`](https://github.com/simple-icons/simple-icons/tree/43ae128a54f326a1f3a5dd64e0b2a18ce14b5e48)
- License: [CC0 1.0 Universal](LICENSE), an exact copy of `LICENSE.md` in the package

To reproduce a file, download the tarball, check the integrity, and compare
`package/icons/<slug>.svg` with the file here. The Web UI does not depend on
the package. It loads the files from `/assets/mcp-presets/` and paints them
in the current text color.

## Icons

The metadata comes from `package/data/simple-icons.json` of the same package.
No icon below has an entry in the `license` field. The Simple Icons
[disclaimer](https://github.com/simple-icons/simple-icons/blob/43ae128a54f326a1f3a5dd64e0b2a18ce14b5e48/DISCLAIMER.md)
states that this does not prove that the icon is CC0. Read the brand
guidelines before you change how an icon appears.

| Preset ID         | Product         | File                 | Brand guidelines                                   |
| ----------------- | --------------- | -------------------- | -------------------------------------------------- |
| `notion`          | Notion          | `notion.svg`         | None listed                                        |
| `atlassian`       | Atlassian       | `atlassian.svg`      | <https://atlassian.design/foundations/logos>       |
| `asana`           | Asana           | `asana.svg`          | <https://asana.com/brand>                          |
| `intercom`        | Intercom        | `intercom.svg`       | <https://www.intercom.com/press>                   |
| `github`          | GitHub          | `github.svg`         | <https://github.com/logos>                         |
| `linear`          | Linear          | `linear.svg`         | None listed                                        |
| `sentry`          | Sentry          | `sentry.svg`         | None listed                                        |
| `vercel`          | Vercel          | `vercel.svg`         | <https://vercel.com/geist/brands>                  |
| `cloudflare`      | Cloudflare      | `cloudflare.svg`     | <https://www.cloudflare.com/trademark/>            |
| `cloudflare-docs` | Cloudflare      | `cloudflare.svg`     | <https://www.cloudflare.com/trademark/>            |
| `supabase`        | Supabase        | `supabase.svg`       | None listed                                        |
| `neon`            | Neon            | `neon.svg`           | <https://neon.com/brand>                           |
| `gmail`           | Gmail           | `gmail.svg`          | None listed                                        |
| `google-drive`    | Google Drive    | `googledrive.svg`    | None listed                                        |
| `google-docs`     | Google Docs     | `googledocs.svg`     | None listed                                        |
| `google-sheets`   | Google Sheets   | `googlesheets.svg`   | None listed                                        |
| `google-slides`   | Google Slides   | `googleslides.svg`   | None listed                                        |
| `google-calendar` | Google Calendar | `googlecalendar.svg` | None listed                                        |
| `google-chat`     | Google Chat     | `googlechat.svg`     | None listed                                        |
| `google-tasks`    | Google Tasks    | `googletasks.svg`    | <https://about.google/brand-resource-center>       |
| `huggingface`     | Hugging Face    | `huggingface.svg`    | <https://huggingface.co/brand>                     |
| `figma`           | Figma           | `figma.svg`          | <https://www.figma.com/using-the-figma-brand/>     |
| `stripe`          | Stripe          | `stripe.svg`         | None listed                                        |
| `paypal`          | PayPal          | `paypal.svg`         | <https://newsroom.paypal-corp.com/media-resources> |

`cloudflare-docs` is the documentation of the same Cloudflare product, so it
uses the Cloudflare icon. Add an icon only when Simple Icons has an icon for
that product. Do not use a company icon for a different product of that
company, and do not use one icon for two different products.

## Trademarks

The product names and icons are trademarks of their owners. Dex uses them only
to identify the service that a preset connects to. This use does not mean that
an owner endorses, sponsors, or is affiliated with Dex. CC0 does not waive
trademark rights (section 4.1 of the license).
