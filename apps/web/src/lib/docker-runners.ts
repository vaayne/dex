import type { DockerRunnerHost, DockerRunnerHostCheck } from "../api/generated/types.gen";
import { machineAddress } from "./runners";

export const DOCKER_IMAGE_ID_PATTERN = /^sha256:[0-9a-f]{64}$/;

export const DOCKER_IMAGE_ID_EXAMPLE =
  "sha256:a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7a8f3c6b7";

export const DOCKER_BUILD_PROFILES = {
  base: {
    label: "Base",
    command: "mise run docker:build-runner",
    summary: "Git, C/C++, Python, and matching dex-agent.",
  },
  dex: {
    label: "Dex toolchain",
    command: "mise run docker:build-runner dex",
    summary: "Adds Go, Bun, Node, golangci-lint, sqlc, Goose, dprint, and prek.",
  },
} as const;

export type DockerBuildProfile = keyof typeof DOCKER_BUILD_PROFILES;

export function defaultDockerOrigin(locationOrigin: string): string {
  return machineAddress(locationOrigin) ?? "";
}

export function normalizeDockerOrigin(raw: string): string {
  return machineAddress(raw) ?? raw.trim();
}

export function validateDockerImageId(raw: string): string | undefined {
  const value = raw.trim();

  if (!value) {
    return "Paste the full sha256 image ID printed by the build command.";
  }

  if (!value.startsWith("sha256:")) {
    return "Start with sha256: and paste the full 64-character image ID, not a tag or short ID.";
  }

  if (!DOCKER_IMAGE_ID_PATTERN.test(value)) {
    return "Expected sha256: followed by 64 lowercase hexadecimal characters.";
  }

  return undefined;
}

export function validateDockerOrigin(raw: string): string | undefined {
  const value = raw.trim();

  if (!value) {
    return "Enter the HTTPS address that containers use to reach Dex.";
  }

  let parsed: URL;

  try {
    parsed = new URL(value);
  } catch {
    return "Enter a valid HTTPS origin such as https://dex.example.org.";
  }

  if (parsed.protocol !== "https:") {
    return "Use an https:// address. Plain HTTP is not allowed.";
  }

  if (parsed.username || parsed.password) {
    return "Do not include credentials in the origin.";
  }

  if ((parsed.pathname && parsed.pathname !== "/") || parsed.search || parsed.hash || value.includes("#")) {
    return "Use only the origin (scheme, host, and optional port) with no path or query.";
  }

  if (machineAddress(value) === null) {
    return "Containers cannot reach localhost. Enter the HTTPS address reachable from the Linux host.";
  }

  return undefined;
}

export type DockerHostStage = "saved" | "offline" | "online" | "ready" | "attention";

export type DockerHostStatus = {
  stage: DockerHostStage;
  label: string;
  tone: "neutral" | "positive" | "notice" | "negative";
};

export function classifyDockerHostStatus(
  host: Pick<DockerRunnerHost, "online" | "paired">,
  check?: DockerRunnerHostCheck,
): DockerHostStatus {
  if (!host.online) {
    if (host.paired) {
      return { stage: "offline", label: "Paired · Offline", tone: "notice" };
    }

    return { stage: "saved", label: "Saved · Waiting to pair", tone: "notice" };
  }

  if (check?.ready) {
    return { stage: "ready", label: "Host checks passed", tone: "positive" };
  }

  if (check && !check.ready) {
    return { stage: "attention", label: "Online · Action needed", tone: "negative" };
  }

  return { stage: "online", label: "Online · Not checked", tone: "neutral" };
}
