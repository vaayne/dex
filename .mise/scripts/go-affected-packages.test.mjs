import assert from "node:assert/strict";
import test from "node:test";
import { checkScope, parseGoListJSON, selectAffectedPackages } from "./go-affected-packages.mjs";

const ROOT = "/repo";

const SAMPLE_PACKAGES = [
  {
    ImportPath: "github.com/vaayne/dex/internal/api",
    Dir: "/repo/internal/api",
    Deps: [],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/apitypes",
    Dir: "/repo/internal/apitypes",
    Deps: [],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/dexoar",
    Dir: "/repo/internal/dexoar",
    TestGoFiles: ["client_test.go"],
    Deps: [],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/engine",
    Dir: "/repo/internal/engine",
    TestGoFiles: ["engine_test.go"],
    Deps: ["github.com/vaayne/dex/internal/dexoar"],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/session",
    Dir: "/repo/internal/session",
    TestGoFiles: ["session_test.go"],
    Deps: ["github.com/vaayne/dex/internal/dexoar"],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/app",
    Dir: "/repo/internal/app",
    TestGoFiles: ["app_test.go"],
    Deps: [
      "github.com/vaayne/dex/internal/dexoar",
      "github.com/vaayne/dex/internal/engine",
      "github.com/vaayne/dex/internal/session",
    ],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/db",
    Dir: "/repo/internal/db",
    XTestGoFiles: ["cli_upgrade_test.go"],
    XTestImports: ["github.com/vaayne/dex/internal/app"],
    Deps: [],
  },
  {
    ImportPath: "github.com/vaayne/dex/apps/native/internal/inapp",
    Dir: "/repo/apps/native/internal/inapp",
    TestGoFiles: ["inapp_test.go"],
    // `go list -json` reports transitive Deps.
    Deps: [
      "github.com/vaayne/dex/internal/app",
      "github.com/vaayne/dex/internal/dexoar",
      "github.com/vaayne/dex/internal/engine",
      "github.com/vaayne/dex/internal/session",
    ],
  },
  {
    ImportPath: "github.com/vaayne/dex/apps/native/internal/webview",
    Dir: "/repo/apps/native/internal/webview",
    TestGoFiles: ["webview_test.go"],
    Deps: [],
  },
  {
    ImportPath: "github.com/vaayne/dex/apps/native",
    Dir: "/repo/apps/native",
    TestGoFiles: ["widgets_test.go"],
    Deps: ["github.com/vaayne/dex/apps/native/internal/webview"],
  },
  {
    ImportPath: "github.com/vaayne/dex/internal/server",
    Dir: "/repo/internal/server",
    TestGoFiles: ["server_test.go"],
    Deps: ["github.com/vaayne/dex/internal/api"],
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
    "github.com/vaayne/dex/apps/native/internal/inapp",
    "github.com/vaayne/dex/internal/db",
    "github.com/vaayne/dex/internal/dexoar",
  ]);
});

test("longest-prefix matching selects the deepest owning package and its importers", () => {
  const noImportPackages = SAMPLE_PACKAGES.map((pkg) =>
    pkg.ImportPath === "github.com/vaayne/dex/apps/native" ? { ...pkg, Deps: [] } : pkg
  );
  assert.deepEqual(selectAffectedPackages(noImportPackages, ["apps/native/internal/webview/foo.go"], ROOT), [
    "github.com/vaayne/dex/apps/native/internal/webview",
  ]);
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["apps/native/internal/webview/foo.go"], ROOT), [
    "github.com/vaayne/dex/apps/native",
    "github.com/vaayne/dex/apps/native/internal/webview",
  ]);
});

test("direct edits to engine select engine and its test dependents, while api edits exclude engine/session/app", () => {
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["internal/engine/foo.go"], ROOT), [
    "github.com/vaayne/dex/apps/native/internal/inapp",
    "github.com/vaayne/dex/internal/db",
    "github.com/vaayne/dex/internal/engine",
  ]);
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["api/openapi.yaml"], ROOT), [
    "github.com/vaayne/dex/internal/server",
  ]);
  const withWasmClient = [
    ...SAMPLE_PACKAGES,
    {
      ImportPath: "github.com/vaayne/dex/apps/native/client",
      Dir: "/repo/apps/native/client",
      TestGoFiles: ["client_test.go"],
      Deps: ["github.com/vaayne/dex/internal/apitypes"],
    },
  ];
  assert.deepEqual(selectAffectedPackages(withWasmClient, ["api/openapi.yaml"], ROOT), [
    "github.com/vaayne/dex/apps/native/client",
    "github.com/vaayne/dex/internal/server",
  ]);
  assert.deepEqual(selectAffectedPackages(withWasmClient, ["api/apitypes-overlay.yaml"], ROOT), [
    "github.com/vaayne/dex/apps/native/client",
  ]);
});

test("go.mod changes select all testable non-integration packages", () => {
  assert.deepEqual(selectAffectedPackages(SAMPLE_PACKAGES, ["go.mod"], ROOT), [
    "github.com/vaayne/dex/apps/native",
    "github.com/vaayne/dex/apps/native/internal/inapp",
    "github.com/vaayne/dex/apps/native/internal/webview",
    "github.com/vaayne/dex/internal/db",
    "github.com/vaayne/dex/internal/dexoar",
    "github.com/vaayne/dex/internal/server",
  ]);
});

test("Check skips Go only for known documentation and version paths", () => {
  assert.deepEqual(checkScope(["CHANGELOG.md", "VERSION", "docs/dev/web.md"]), { go: false, ui: false });
  for (const file of ["internal/api/server.gen.go", "plugins/x/x.go", "internal/db/query.sql"]) {
    assert.deepEqual(checkScope(["README.md", file]), { go: true, ui: false });
  }
  for (const file of ["go.mod", "go.sum", "apps/web/bun.lock", "apps/web/src/api/generated/a.ts", "apps/native/a.go", "apps/assets/a", ".mise/scripts/check-go", "unknown"]) {
    assert.deepEqual(checkScope([file]), { go: true, ui: true }, file);
  }
  assert.deepEqual(checkScope([]), { go: true, ui: true });
});

test("an unknown range includes direct-only packages", () => {
  assert.ok(selectAffectedPackages(SAMPLE_PACKAGES, [], ROOT).includes("github.com/vaayne/dex/internal/engine"));
});
