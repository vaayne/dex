import assert from "node:assert/strict";
import test from "node:test";
import { parseGoListJSON, selectAffectedPackages } from "./go-affected-packages.mjs";

const ROOT = "/repo";

const SAMPLE_PACKAGES = [
  {
    ImportPath: "github.com/recally-io/dex/internal/api",
    Dir: "/repo/internal/api",
    Deps: [],
  },
  {
    ImportPath: "github.com/recally-io/dex/internal/dexoar",
    Dir: "/repo/internal/dexoar",
    TestGoFiles: ["client_test.go"],
    Deps: [],
  },
  {
    ImportPath: "github.com/recally-io/dex/internal/engine",
    Dir: "/repo/internal/engine",
    TestGoFiles: ["engine_test.go"],
    Deps: ["github.com/recally-io/dex/internal/dexoar"],
  },
  {
    ImportPath: "github.com/recally-io/dex/internal/session",
    Dir: "/repo/internal/session",
    TestGoFiles: ["session_test.go"],
    Deps: ["github.com/recally-io/dex/internal/dexoar"],
  },
  {
    ImportPath: "github.com/recally-io/dex/internal/app",
    Dir: "/repo/internal/app",
    TestGoFiles: ["app_test.go"],
    Deps: [
      "github.com/recally-io/dex/internal/dexoar",
      "github.com/recally-io/dex/internal/engine",
      "github.com/recally-io/dex/internal/session",
    ],
  },
  {
    ImportPath: "github.com/recally-io/dex/internal/db",
    Dir: "/repo/internal/db",
    XTestGoFiles: ["cli_upgrade_test.go"],
    XTestImports: ["github.com/recally-io/dex/internal/app"],
    Deps: [],
  },
  {
    ImportPath: "github.com/recally-io/dex/apps/native/internal/inapp",
    Dir: "/repo/apps/native/internal/inapp",
    TestGoFiles: ["inapp_test.go"],
    // `go list -json` reports transitive Deps.
    Deps: [
      "github.com/recally-io/dex/internal/app",
      "github.com/recally-io/dex/internal/dexoar",
      "github.com/recally-io/dex/internal/engine",
      "github.com/recally-io/dex/internal/session",
    ],
  },
  {
    ImportPath: "github.com/recally-io/dex/apps/native/internal/webview",
    Dir: "/repo/apps/native/internal/webview",
    TestGoFiles: ["webview_test.go"],
    Deps: [],
  },
  {
    ImportPath: "github.com/recally-io/dex/apps/native",
    Dir: "/repo/apps/native",
    TestGoFiles: ["widgets_test.go"],
    Deps: ["github.com/recally-io/dex/apps/native/internal/webview"],
  },
  {
    ImportPath: "github.com/recally-io/dex/internal/server",
    Dir: "/repo/internal/server",
    TestGoFiles: ["server_test.go"],
    Deps: ["github.com/recally-io/dex/internal/api"],
  },
];

test("parseGoListJSON handles concatenated objects and braces inside strings", () => {
  const raw = `{"ImportPath":"a","Doc":"uses {braces} and \\"quotes\\"}"}\n{"ImportPath":"b","Deps":["a"]}`;
  assert.deepEqual(parseGoListJSON(raw), [
    { ImportPath: "a", Doc: 'uses {braces} and "quotes"}' },
    { ImportPath: "b", Deps: ["a"] },
  ]);
});

test("docs-only changes select no packages", () => {
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["docs/dev/releasing.md", "README.md"], ROOT), []);
});

test("packages/dexoar changes select dexoar and transitive test dependents without heavy packages", () => {
  const selected = selectAffectedPackages(SAMPLE_PACKAGES, ["packages/dexoar/src/index.ts"], ROOT);
  assert.deepEqual(selected, [
    "github.com/recally-io/dex/apps/native/internal/inapp",
    "github.com/recally-io/dex/internal/db",
    "github.com/recally-io/dex/internal/dexoar",
  ]);
});

test("longest-prefix matching selects the deepest owning package and its importers", () => {
  const noImportPackages = SAMPLE_PACKAGES.map((pkg) =>
    pkg.ImportPath === "github.com/recally-io/dex/apps/native" ? { ...pkg, Deps: [] } : pkg
  );
  assert.deepEqual(selectAffectedPackages(noImportPackages, ["apps/native/internal/webview/foo.go"], ROOT), [
    "github.com/recally-io/dex/apps/native/internal/webview",
  ]);
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["apps/native/internal/webview/foo.go"], ROOT), [
    "github.com/recally-io/dex/apps/native",
    "github.com/recally-io/dex/apps/native/internal/webview",
  ]);
});

test("direct edits to engine select engine and its test dependents, while api edits exclude engine/session/app", () => {
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["internal/engine/foo.go"], ROOT), [
    "github.com/recally-io/dex/apps/native/internal/inapp",
    "github.com/recally-io/dex/internal/db",
    "github.com/recally-io/dex/internal/engine",
  ]);
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["api/openapi.yaml"], ROOT), [
    "github.com/recally-io/dex/internal/server",
  ]);
});

test("go.mod changes select all testable non-integration packages", () => {
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["go.mod"], ROOT), [
    "github.com/recally-io/dex/apps/native",
    "github.com/recally-io/dex/apps/native/internal/inapp",
    "github.com/recally-io/dex/apps/native/internal/webview",
    "github.com/recally-io/dex/internal/db",
    "github.com/recally-io/dex/internal/dexoar",
    "github.com/recally-io/dex/internal/server",
  ]);
});
