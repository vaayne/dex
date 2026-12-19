# Provider logos

These provider logos are vendored for the quota UI. The web app serves this directory at `/assets/providers/` through the existing `apps/web/public/assets` symlink.

## Source

- Package: `@lobehub/icons-static-svg@1.107.0`
- Source: <https://cdn.jsdelivr.net/npm/@lobehub/icons-static-svg@1.107.0/icons/>
- License and trademark terms: see the upstream package metadata.

Color assets use external SVG files so gradient definitions stay isolated. OpenAI, Cursor, and OpenCode are inlined as current-color paths in `apps/web/src/components/provider-logo.tsx` for automatic light and dark theme contrast.
