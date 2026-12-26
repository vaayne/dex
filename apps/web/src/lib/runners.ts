import type {
  IssueRunnerCodeResponse,
  Runner,
  RunnerConfig,
  RunnerTestResult,
  SshHostEntry,
} from "../api/generated/types.gen";

export type SandboxPreset = "cloud" | "local" | "custom" | "beam";

export const runnerIdPattern = /^[a-z0-9][a-z0-9-]{0,31}$/;

const reservedRunnerIds = new Set(["local", "probe", "ssh-config", "default", "new", "all"]);

export function validateRunnerId(raw: string): string | undefined {
  const id = raw.trim();

  if (!id) return undefined;

  if (!runnerIdPattern.test(id)) {
    return "Use 1 to 32 lowercase letters, digits, or hyphens. Start with a letter or digit.";
  }

  if (reservedRunnerIds.has(id)) {
    return `"${id}" is a reserved Runner ID. Choose another ID.`;
  }

  return undefined;
}

export function validateRunnerName(raw: string): string | undefined {
  const name = raw.trim();

  if (!name || Array.from(name).length > 60) {
    return "Enter a name between 1 and 60 characters.";
  }

  if (name.toLowerCase() === "local") {
    return '"local" is reserved for the built-in Local Runner.';
  }

  return undefined;
}

export function slugifyRunnerId(name: string): string {
  const slug = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32)
    .replace(/-+$/, "");

  if (!slug || reservedRunnerIds.has(slug)) return "";

  return slug;
}

function isCustomE2BConfig(cfg: RunnerConfig): boolean {
  return !!(cfg.apiUrl || cfg.domain || cfg.envdUrl);
}

function isLocalHostname(host: string): boolean {
  const clean = host.trim().toLowerCase().replace(/\.+$/, "");

  return clean === "localhost" || clean === "127.0.0.1" || clean === "::1" || clean.endsWith(".localhost");
}

function urlHostname(raw: string): string {
  const expanded = raw.replaceAll("{sandboxId}", "sbx").replaceAll("{port}", "49983");

  try {
    return new URL(expanded).hostname;
  } catch {
    return "";
  }
}

export function detectSandboxPreset(cfg: RunnerConfig): SandboxPreset {
  if (cfg.backend === "beam") return "beam";

  if (!isCustomE2BConfig(cfg)) return "cloud";

  if (
    (cfg.apiUrl && isLocalHostname(urlHostname(cfg.apiUrl))) ||
    (cfg.envdUrl && isLocalHostname(urlHostname(cfg.envdUrl))) ||
    (cfg.domain && isLocalHostname(cfg.domain))
  ) {
    return "local";
  }

  return "custom";
}

// runnerKindBadge names how Dex reaches the environment. It never shows the stored
// kind, because a kind names our transport and the user thinks in machines.
export function runnerKindBadge(env: Pick<Runner, "kind" | "config">): string {
  if (env.kind === "ssh") return "Machine · SSH";

  if (env.kind === "runner")
    return env.config.transport === "tailcat" ? "Machine · Tailcat" : "Machine · Outbound";

  const preset = detectSandboxPreset(env.config);

  return `Sandbox · ${{ cloud: "E2B", local: "Local Docker / VM", custom: "Custom", beam: "Beam" }[preset]}`;
}

export function runnerOptionLabel(env: Pick<Runner, "name" | "kind" | "config">): string {
  return `${env.name} (${runnerKindBadge(env)})`;
}

export function runnerBotHint(env: Pick<Runner, "name" | "kind" | "config">): string {
  if (env.kind === "ssh") {
    return `Runs tools on ${env.name} over SSH (${formatSshTarget(env.config)}).`;
  }

  if (env.kind === "runner") return `Runs tools on ${env.name} through dex-agent.`;

  if (detectSandboxPreset(env.config) === "local") {
    return `Runs tools in ${env.name}, a local sandbox.`;
  }

  if (env.config.backend === "beam") return `Runs tools in ${env.name}, a Beam sandbox.`;

  return `Runs tools in ${env.name}, an E2B sandbox.`;
}

// machineAddress returns the canonical HTTPS origin of a machine listener, or null when the
// target machine cannot use the address.
export function machineAddress(address: string): string | null {
  let url: URL;

  try {
    url = new URL(address.trim());
  } catch {
    return null;
  }

  const host = url.hostname.replace(/^\[|\]$/g, "");

  if (
    url.protocol !== "https:" ||
    url.username ||
    url.password ||
    url.pathname !== "/" ||
    url.search ||
    url.hash ||
    isLocalHostname(host) ||
    host === "0.0.0.0" ||
    host === "::" ||
    url.origin.includes("'")
  ) {
    return null;
  }

  return url.origin;
}

// machineInstallCommand builds the one command that enrolls a machine. The machine trades the
// code for a token. By default, the runner uses the account that runs the command.
export function machineInstallCommand(address: string, id: string, code: string): string | null {
  const origin = machineAddress(address);

  if (!origin || !/^[a-z\d-]+$/i.test(id) || !/^[A-Z\d]{20,64}$/i.test(code)) {
    return null;
  }

  return `curl -fsSL '${origin}/install-machine.sh' | sh -s -- '${origin}' '${id}' '${code}'`;
}

export function formatSshTarget(cfg: RunnerConfig): string {
  const prefix = cfg.user ? `${cfg.user}@` : "";
  const suffix = cfg.port ? `:${cfg.port}` : "";

  return `${prefix}${cfg.host ?? ""}${suffix}`;
}

export function formatResolvedSshHost(entry: SshHostEntry): string {
  const prefix = entry.user ? `${entry.user}@` : "";
  const host = entry.hostName || entry.alias;
  const suffix = entry.port ? `:${entry.port}` : "";
  const jump = entry.proxyJump ? ` via ${entry.proxyJump}` : "";

  return `${prefix}${host}${suffix}${jump}`;
}

export function formatSandboxRuntimeSummary(cfg: RunnerConfig): string {
  if (cfg.apiUrl) return cfg.apiUrl;

  if (cfg.domain) return `https://api.${cfg.domain}`;

  if (cfg.envdUrl) return cfg.envdUrl;

  return "E2B Cloud (e2b.app)";
}

export function formatSandboxDiskSummary(cfg: RunnerConfig): string {
  const ws = cfg.workspaceDir || "/home/user/workspace";
  const timeout = cfg.timeoutSeconds ?? 300;

  if (cfg.autoPause === false) {
    return `Ephemeral · ${ws} (wipes after ${timeout}s idle or reset)`;
  }

  return `Snapshot-persisted · ${ws} (pauses after ${timeout}s idle)`;
}

export function formatSshDiskSummary(cfg: RunnerConfig): string {
  const base = cfg.workspaceDir || "~/.dex/agents";

  return `Persistent · ${base}/<bot-id>/workspace`;
}

export function runnerAttention(
  env: Pick<Runner, "kind" | "runner">,
  serverVersion?: string,
  probe?: RunnerTestResult,
): { label: string; tone: "notice" | "negative" } | undefined {
  if (env.kind === "ssh" && probe?.hostKeyChanged) {
    return { label: "SSH host key changed", tone: "negative" };
  }

  if (env.kind !== "runner") return undefined;

  const runner = env.runner;

  if (!runner?.online) return { label: "Offline", tone: "negative" };

  if (serverVersion && serverVersion !== "dev" && runner.version && runner.version !== serverVersion) {
    return {
      label: runner.canSelfUpdate ? `Update to ${serverVersion} needed` : "Manual update needed",
      tone: "notice",
    };
  }

  return undefined;
}

// Keep the shared address and one-time code out of the agent argument list.
export function tailcatCommand(id: string, code: string, address: string): string | null {
  if (!runnerIdPattern.test(id) || !/^[A-Za-z0-9]{20,64}$/.test(code) || !/^tc[A-Za-z0-9_-]+$/.test(address))
    return null;

  return `printf '%s\\n' '${address}' '${code}' | dex-agent enroll -tailcat -mode user -id '${id}' && dex-agent run`;
}

// Keep the private values in a shell builtin. Only the verified installer gets
// them on stdin. The release host sees the public tag and filenames.
export function tailcatInstallCommand(id: string, issued: IssueRunnerCodeResponse): string | null {
  const { installerTag: tag, installerSHA256: digest, tailcatAddress: address, code } = issued;

  if (!address || !tailcatCommand(id, code, address)) return null;

  if (!tag || tag === "v0.0.0-dev" || !/^v\d+\.\d+\.\d+(?:-[\w.-]+)?(?:\+[\w.-]+)?$/.test(tag)) return null;

  if (!digest || !/^[a-f0-9]{64}$/.test(digest)) return null;

  const url = `https://raw.githubusercontent.com/vaayne/dex/refs/tags/${tag}/internal/server/install-machine.sh`;

  return [
    "(set +x; d=$(mktemp -d) || exit 1;",
    `trap 'rm -rf "$d"' EXIT;`,
    `curl -q -fsSL --proto "=https" -o "$d/install" '${url}' </dev/null || { echo "Matching Dex installer unavailable" >&2; exit 1; };`,
    'if command -v sha256sum >/dev/null; then sum=$(sha256sum "$d/install"); else sum=$(shasum -a 256 "$d/install"); fi;',
    `[ "\${sum%% *}" = '${digest}' ] || { echo "Dex installer checksum failed" >&2; exit 1; };`,
    `printf '%s\\n' '${address}' '${code}' | sh "$d/install" --tailcat '${tag}' '${id}')`,
  ].join(" ");
}

export function tailcatPath(status: Runner["runner"]): string | null {
  if (!status?.online) return null;

  if (status.path === "direct") return "Direct UDP";

  if (status.path === "derp") return "DERP relay";

  return "Path unknown";
}
