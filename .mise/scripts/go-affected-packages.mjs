import { execFileSync } from "node:child_process";
import path from "node:path";
import { pathToFileURL } from "node:url";

const INTERNAL_APP = "github.com/recally-io/dex/internal/app";
const DIRECT_ONLY_HEAVY = new Set([
  "github.com/recally-io/dex/internal/engine",
  "github.com/recally-io/dex/internal/session",
]);
const EXPLICIT_PREFIXES = [
  { prefix: "packages/dexoar/", pkg: "github.com/recally-io/dex/internal/dexoar" },
];
const EXPLICIT_FILES = new Map([
  ["api/openapi.yaml", "github.com/recally-io/dex/internal/api"],
]);

function normalizePath(p) {
  return p.replaceAll("\\", "/").replace(/^\.\//, "");
}

// Parse concatenated JSON objects emitted by `go list -json ./...`, ignoring
// braces inside quoted strings.
export function parseGoListJSON(raw) {
  const objects = [];
  let depth = 0;
  let start = -1;
  let inString = false;
  let escaped = false;

  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i];
    if (inString) {
      if (escaped) {
        escaped = false;
      } else if (ch === "\\") {
        escaped = true;
      } else if (ch === '"') {
        inString = false;
      }
      continue;
    }
    if (ch === '"') {
      inString = true;
    } else if (ch === "{") {
      if (depth === 0) start = i;
      depth++;
    } else if (ch === "}") {
      depth--;
      if (depth === 0 && start >= 0) {
        objects.push(JSON.parse(raw.slice(start, i + 1)));
        start = -1;
      }
    }
  }
  return objects;
}

export function selectAffectedPackages(packages, changedFiles, root) {
  const pkgByPath = new Map();
  const byDir = [];

  for (const pkg of packages) {
    pkgByPath.set(pkg.ImportPath, pkg);
    if (!pkg.Dir) continue;
    const relDir = normalizePath(path.relative(root, pkg.Dir));
    if (!relDir || relDir === "." || relDir.startsWith("..")) continue;
    byDir.push({ importPath: pkg.ImportPath, relDir });
  }
  // Longest-prefix match maps a file to its deepest owning package.
  byDir.sort((a, b) => b.relDir.length - a.relDir.length);

  const direct = new Set();
  let allNonIntegration = false;

  for (const rawFile of changedFiles) {
    const file = normalizePath(rawFile.trim());
    if (!file) continue;
    if (file === "go.mod" || file === "go.sum") {
      allNonIntegration = true;
      continue;
    }
    const exactPkg = EXPLICIT_FILES.get(file);
    if (exactPkg) {
      direct.add(exactPkg);
      continue;
    }
    let matchedExplicit = false;
    for (const rule of EXPLICIT_PREFIXES) {
      if (file.startsWith(rule.prefix)) {
        direct.add(rule.pkg);
        matchedExplicit = true;
      }
    }
    if (matchedExplicit) continue;

    for (const entry of byDir) {
      if (file === entry.relDir || file.startsWith(`${entry.relDir}/`)) {
        direct.add(entry.importPath);
        break;
      }
    }
  }

  const hasAffectedDep = (pkg) => {
    for (const dep of pkg.Deps ?? []) {
      if (direct.has(dep)) return true;
    }
    const testImports = [
      ...(pkg.TestImports ?? []),
      ...(pkg.XTestImports ?? []),
    ];
    for (const imp of testImports) {
      if (direct.has(imp)) return true;
      const impPkg = pkgByPath.get(imp);
      for (const dep of impPkg?.Deps ?? []) {
        if (direct.has(dep)) return true;
      }
    }
    return false;
  };

  const selected = [];
  for (const pkg of packages) {
    const hasTests = (pkg.TestGoFiles?.length ?? 0) + (pkg.XTestGoFiles?.length ?? 0) > 0;
    if (!hasTests) continue;
    if (pkg.ImportPath === INTERNAL_APP) continue;

    if (DIRECT_ONLY_HEAVY.has(pkg.ImportPath)) {
      if (direct.has(pkg.ImportPath)) selected.push(pkg.ImportPath);
      continue;
    }
    if (allNonIntegration || direct.has(pkg.ImportPath) || hasAffectedDep(pkg)) {
      selected.push(pkg.ImportPath);
    }
  }
  return selected.sort();
}

function git(args, cwd) {
  return execFileSync("git", args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
}

function refExists(ref, cwd) {
  try {
    execFileSync("git", ["cat-file", "-e", `${ref}^{commit}`], { cwd, stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

function detectChangedFiles(base, head, cwd) {
  let effectiveBase = base?.trim() ?? "";
  if (!effectiveBase || /^0+$/.test(effectiveBase) || !refExists(effectiveBase, cwd)) {
    if (refExists("HEAD~1", cwd)) {
      effectiveBase = "HEAD~1";
    } else {
      return ["go.mod"];
    }
  }
  let output;
  try {
    output = git(["diff", "--name-only", `${effectiveBase}...${head}`], cwd);
  } catch {
    output = git(["diff", "--name-only", effectiveBase, head], cwd);
  }
  return output.split("\n").filter(Boolean);
}

function main() {
  const [, , base = "origin/main", head = "HEAD"] = process.argv;
  const root = process.env.MISE_PROJECT_ROOT || git(["rev-parse", "--show-toplevel"], process.cwd()).trim();
  const raw = execFileSync("go", ["list", "-json", "./..."], {
    cwd: root,
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024,
  });
  const packages = parseGoListJSON(raw);
  const changedFiles = detectChangedFiles(base, head, root);
  const selected = selectAffectedPackages(packages, changedFiles, root);
  if (selected.length > 0) {
    process.stdout.write(`${selected.join("\n")}\n`);
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  main();
}
