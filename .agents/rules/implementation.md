# Implementation

Read this before you change code, dependencies, or stored data.

`go list -f '{{.ImportPath}}: {{.Doc}}' ./...` prints the module map. Package
docs state each package's invariants; read them before you edit a package.
`golangci-lint` (depguard) and `mise run check:native` enforce the package
boundaries.

- Go code: follow the `use-modern-go` skill in `.agents/skills/`.
- A new dependency needs the user's approval. Prefer the standard library,
  then a dependency the repository already has.
- Pin the PiG module version. When you change it, validate the model, tool,
  cancellation, and storage boundaries.
- Business packages define their own tools and prompt sections;
  `internal/app` registers them.
- Application settings live in `control.sqlite`, owned by the package of the
  setting. Do not add an environment variable or a file for a setting.
- `api/openapi.yaml` owns the HTTP contract. Change it first, then run
  `mise run generate:api`. When a schema uses `x-go-type`, keep its fields and
  the Go type's JSON tags in sync.
- A fix covers every entry point with the same failure mechanism. Search for
  the pattern, and re-check the callers, the stored data, and the tests that
  depend on the old meaning.

For Web components, follow the [Web UI rules](../../apps/web/AGENTS.md#components-and-theme).
