import { describe, expect, test } from "vite-plus/test";
import {
  DOCKER_IMAGE_ID_EXAMPLE,
  classifyDockerHostStatus,
  defaultDockerOrigin,
  normalizeDockerOrigin,
  validateDockerImageId,
  validateDockerOrigin,
} from "./docker-runners";

describe("validateDockerImageId", () => {
  test("accepts a full lowercase sha256 image ID", () => {
    expect(validateDockerImageId(DOCKER_IMAGE_ID_EXAMPLE)).toBeUndefined();
    expect(validateDockerImageId(`  ${DOCKER_IMAGE_ID_EXAMPLE}  `)).toBeUndefined();
  });

  test("rejects empty values, tags, short digests, and uppercase hex", () => {
    expect(validateDockerImageId("")).toMatch(/Paste the full sha256/);
    expect(validateDockerImageId("dex-runner:base")).toMatch(/not a tag or short ID/);
    expect(validateDockerImageId("sha256:a8f3c6b7")).toMatch(/64 lowercase hexadecimal/);
    expect(validateDockerImageId(DOCKER_IMAGE_ID_EXAMPLE.toUpperCase())).toMatch(/Start with sha256:/);
    expect(validateDockerImageId(`sha256:${"A".repeat(64)}`)).toMatch(/64 lowercase hexadecimal/);
  });
});

describe("defaultDockerOrigin and validateDockerOrigin", () => {
  test("prefills only reliable non-local HTTPS origins", () => {
    expect(defaultDockerOrigin("https://dex.example.org")).toBe("https://dex.example.org");
    expect(defaultDockerOrigin("https://dex.example.org:8443/")).toBe("https://dex.example.org:8443");
    expect(defaultDockerOrigin("http://dex.example.org")).toBe("");
    expect(defaultDockerOrigin("https://localhost:8443")).toBe("");
    expect(defaultDockerOrigin("http://127.0.0.1:18787")).toBe("");
  });

  test("validates and normalizes HTTPS origins", () => {
    expect(validateDockerOrigin("https://dex.example.org")).toBeUndefined();
    expect(validateDockerOrigin("https://dex.example.org/")).toBeUndefined();
    expect(normalizeDockerOrigin("https://dex.example.org/")).toBe("https://dex.example.org");

    expect(validateDockerOrigin("")).toMatch(/Enter the HTTPS address/);
    expect(validateDockerOrigin("http://dex.example.org")).toMatch(/Plain HTTP is not allowed/);
    expect(validateDockerOrigin("https://dex.example.org/settings")).toMatch(/no path or query/);
    expect(validateDockerOrigin("https://localhost:8443")).toMatch(/cannot reach localhost/);
    expect(validateDockerOrigin("https://127.0.0.1:8443")).toMatch(/cannot reach localhost/);
    expect(validateDockerOrigin("https://user:pass@dex.example.org")).toMatch(/credentials/);
  });
});

describe("classifyDockerHostStatus", () => {
  test("distinguishes unpaired, paired offline, online/unverified, online/action-needed, and ready for tasks", () => {
    expect(classifyDockerHostStatus({ online: false, paired: false })).toEqual({
      stage: "saved",
      label: "Saved · Waiting to pair",
      tone: "notice",
    });

    expect(classifyDockerHostStatus({ online: false, paired: true })).toEqual({
      stage: "offline",
      label: "Paired · Offline",
      tone: "notice",
    });

    expect(classifyDockerHostStatus({ online: true, paired: true })).toEqual({
      stage: "online",
      label: "Online · Not checked",
      tone: "neutral",
    });

    expect(
      classifyDockerHostStatus(
        { online: true, paired: true },
        {
          ready: false,
          online: true,
          paired: true,
          configured: true,
          linuxAgent: true,
          rootlessDocker: false,
          imagePresent: false,
          blockers: [],
          message: "Management host must run a dedicated rootless Docker daemon.",
        },
      ),
    ).toEqual({
      stage: "attention",
      label: "Online · Action needed",
      tone: "negative",
    });

    expect(
      classifyDockerHostStatus(
        { online: true, paired: true },
        {
          ready: true,
          online: true,
          paired: true,
          configured: true,
          linuxAgent: true,
          rootlessDocker: true,
          imagePresent: true,
          blockers: [],
          message: "Host checks passed (Linux dex-agent, rootless Docker, and pinned image verified).",
        },
      ),
    ).toEqual({
      stage: "ready",
      label: "Host checks passed",
      tone: "positive",
    });
  });
});
