# Testing

- Start fixes with a failing regression test. Before user-visible changes,
  write a `TestUser...` scenario (Given/When/Then). Record the command and
  target assertion failure. Recover missing proof with a Go overlay or
  isolated checkout. Leave shared files intact. Repeat after the change.
- Assert observable behavior. Use real engine, SQLite, HTTP and MCP
  (`internal/mcptest`). No mocks. Fake only external services or providers
  ([faux](../../internal/engine/fake.go) with `DEX_FAKE_MODEL=1`).
- Use `t.Parallel()` unless changing process state. Use `db.Open` under
  `t.TempDir()`, explicit tool environments and isolated extension homes.
  Never use production data. Only upgrade tests in `internal/db` seed old
  databases with `sql.Open` and Goose.
- Poll with deadlines (at least 10 s for engine or MCP turns). Do not use fixed sleeps.
  Report the last state. Close apps, engines and watches.
  Cover transcript deltas, block replacement,
  tool ordering, resets, history, task markers, queued input and withdrawal.
  Test recovery across reconnects and independent reader cancellation.
  Keep Web and server imports out of engine and session race shards.
