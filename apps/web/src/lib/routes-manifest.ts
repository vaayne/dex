import rawManifest from "../../../../internal/uiconfig/routes.json";

export type RouteOwner = "native" | "surface" | "redirect";

export type RouteSpec = {
  id: string;
  pattern: string;
  owner: RouteOwner;
  target?: string;
  search?: readonly string[];
};

export type RouteManifest = {
  version: number;
  defaultPath: string;
  routes: readonly RouteSpec[];
};

export type RouteResolution = {
  path: string;
  spec: RouteSpec;
  params: Record<string, string>;
};

// SAFETY: routes.json is validated by internal/uiconfig/routes_test.go and conforms to RouteManifest.
export const routeManifest = rawManifest as RouteManifest;

function normalizeRawPath(raw: string): string {
  const trimmed = raw.trim();

  if (!trimmed || !trimmed.startsWith("/") || trimmed.startsWith("//") || trimmed.includes("\\")) {
    return "";
  }

  return trimmed;
}

function cleanPathname(pathname: string): string {
  if (!pathname || pathname === "/") return "/";

  const trimmed = pathname.replace(/\/+$/, "");

  return trimmed || "/";
}

function splitSegments(pathname: string): string[] {
  const trimmed = pathname.replace(/^\/+|\/+$/g, "");

  return trimmed ? trimmed.split("/") : [];
}

function isPositiveInt(value: string): boolean {
  return /^[1-9]\d*$/.test(value);
}

type PathParts = {
  pathname: string;
  search: string;
  hash: string;
};

function splitPathParts(rawPath: string): PathParts {
  const hashIdx = rawPath.indexOf("#");
  const withoutHash = hashIdx === -1 ? rawPath : rawPath.slice(0, hashIdx);
  const hash = hashIdx === -1 ? "" : rawPath.slice(hashIdx);
  const queryIdx = withoutHash.indexOf("?");
  const pathname = queryIdx === -1 ? withoutHash : withoutHash.slice(0, queryIdx);
  const search = queryIdx === -1 ? "" : withoutHash.slice(queryIdx);

  return { pathname: cleanPathname(pathname), search, hash };
}

function matchPathname(pathname: string): { spec: RouteSpec; params: Record<string, string> } | null {
  const pathSegs = splitSegments(pathname);

  for (const spec of routeManifest.routes) {
    const patternSegs = splitSegments(spec.pattern);

    if (patternSegs.length !== pathSegs.length) continue;

    const params: Record<string, string> = {};
    let matched = true;

    for (let i = 0; i < patternSegs.length; i++) {
      const pat = patternSegs[i]!;
      const seg = pathSegs[i]!;

      if (pat.startsWith("$")) {
        const name = pat.slice(1);

        if (!seg || (name === "sessionId" && !isPositiveInt(seg))) {
          matched = false;
          break;
        }

        params[name] = seg;
        continue;
      }

      if (pat !== seg) {
        matched = false;
        break;
      }
    }

    if (matched) return { spec, params };
  }

  return null;
}

function expandRedirect(
  target: string,
  params: Record<string, string>,
  search: string,
  hash: string,
): string {
  let resolved = target;

  for (const [key, value] of Object.entries(params)) {
    resolved = resolved.replaceAll(`$${key}`, value);
  }

  const targetParts = splitPathParts(resolved);
  const finalSearch = targetParts.search || search;
  const finalHash = targetParts.hash || hash;

  return `${targetParts.pathname}${finalSearch}${finalHash}`;
}

export function resolveRoute(rawPath: string): RouteResolution | null {
  let current = normalizeRawPath(rawPath);

  if (!current) return null;

  for (let hop = 0; hop < 4; hop++) {
    const parts = splitPathParts(current);
    const match = matchPathname(parts.pathname);

    if (!match) return null;

    if (match.spec.owner !== "redirect") {
      return {
        path: `${parts.pathname}${parts.search}${parts.hash}`,
        spec: match.spec,
        params: match.params,
      };
    }

    if (!match.spec.target) return null;

    current = expandRedirect(match.spec.target, match.params, parts.search, parts.hash);
  }

  return null;
}

function isRunnersDesktopRoute(spec: RouteSpec, search: string): boolean {
  if (spec.id !== "settings-runners" || !search) return false;

  return Boolean(new URLSearchParams(search).get("desktop")?.trim());
}

export function isSurfacePath(rawPath: string): boolean {
  const resolved = resolveRoute(rawPath);

  if (!resolved) return false;

  const { search } = splitPathParts(resolved.path);

  return resolved.spec.owner === "surface" || isRunnersDesktopRoute(resolved.spec, search);
}

export function isNativeHostPath(rawPath: string): boolean {
  const resolved = resolveRoute(rawPath);

  if (!resolved) return false;

  const { search } = splitPathParts(resolved.path);

  return resolved.spec.owner === "native" && !isRunnersDesktopRoute(resolved.spec, search);
}
