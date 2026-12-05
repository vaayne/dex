// Package engine runs bot execution on PiG: Harnesses, execution storage, model access, the
// tool runtime, and the transcript projection.
//
// Only this package opens <data dir>/agents/<id>/state.sqlite and calls PiG bot execution, and
// only one Dex process uses a data directory. Callers use the typed methods of Bots and
// [Ref]; do not add a serialized protocol or a backend subprocess. The engine keeps one
// transcript projection for history, snapshots, and incremental events.
//
// PiG saves extension names and order with each session, so keep both stable. Tools and stdio
// MCP servers get an explicit environment; the engine never changes the process environment.
// Keep slow resource work outside the global state lock.
package engine
