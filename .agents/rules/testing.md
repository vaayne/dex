# Testing

Read this before you write or change a test.

- Test what a user or a caller observes, not private functions, call order,
  or internal state.
- Before a user-visible change, write the acceptance test. Name it from the
  user view (`TestUser...`) and write the body as Given / When / Then. A bug
  fix starts with a test that reproduces the bug.
- Prove a regression test: remove the fix and run the test. It must fail on
  the target behavior. Do this in a Go overlay or an isolated checkout, not by
  reverting files in a shared checkout.
- Fake only external services. `DEX_FAKE_MODEL=1` selects the
  [faux provider](../../internal/engine/fake.go): `faux/echo` replies with
  text, and `faux/tool` with `<tool name> <JSON arguments>` calls a tool.
- Do not wait with a fixed sleep. Poll the observable condition with a
  deadline of at least 10 s for real engine or MCP turns, and fail with the
  last observed state.
- Give each test its own `t.TempDir()` data directory and an explicit tool
  environment. Open control databases with `db.Open`. Close every `app.App`,
  `engine.Bots`, and watch that the test starts.
- Call `t.Parallel()` unless the test changes process-wide state.
