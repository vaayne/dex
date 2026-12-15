import { expect, test } from "vite-plus/test";
import {
  detectSandboxPreset,
  runnerBotHint,
  runnerKindBadge,
  runnerOptionLabel,
  formatSandboxDiskSummary,
  machineInstallCommand,
  slugifyRunnerId,
  validateRunnerId,
  validateRunnerName,
} from "./runners";

test("Runner labels name the type and connection without exposing the stored kind", () => {
  const ssh = { name: "MacMini", kind: "ssh" as const, config: { host: "macmini", user: "ops" } };
  const outbound = { name: "Build host", kind: "runner" as const, config: {} };
  const cloud = { name: "Cloud", kind: "e2b" as const, config: { template: "base" } };

  const localDocker = {
    name: "Docker Gateway",
    kind: "e2b" as const,
    config: { apiUrl: "http://localhost:3000", autoPause: false, timeoutSeconds: 3600 },
  };

  const remoteCustom = {
    name: "Remote K8s",
    kind: "e2b" as const,
    config: { apiUrl: "https://sandbox.internal:8443" },
  };

  expect(runnerKindBadge(ssh)).toBe("Machine · SSH");
  expect(runnerKindBadge(outbound)).toBe("Machine · Outbound");
  expect(runnerKindBadge(cloud)).toBe("Sandbox · E2B");
  expect(runnerKindBadge(localDocker)).toBe("Sandbox · Local Docker / VM");
  expect(runnerKindBadge(remoteCustom)).toBe("Sandbox · Custom");

  expect(runnerOptionLabel(ssh)).toBe("MacMini (Machine · SSH)");
  expect(runnerOptionLabel(localDocker)).toBe("Docker Gateway (Sandbox · Local Docker / VM)");
  expect(runnerBotHint(ssh)).toBe("Runs tools on MacMini over SSH (ops@macmini).");

  expect(detectSandboxPreset(cloud.config)).toBe("cloud");
  expect(detectSandboxPreset(localDocker.config)).toBe("local");
  expect(detectSandboxPreset(remoteCustom.config)).toBe("custom");
  expect(formatSandboxDiskSummary(localDocker.config)).toContain("Ephemeral");
  expect(formatSandboxDiskSummary(cloud.config)).toContain("Snapshot-persisted");
});

test("machine setup uses one install command", () => {
  const code = "ABCDEFGH23456789ABCDEFGH";
  expect(machineInstallCommand("http://192.0.2.10", "env-id", code)).toBeNull();
  expect(machineInstallCommand("https://127.0.0.1", "env-id", code)).toBeNull();
  expect(machineInstallCommand("https://user@192.0.2.10", "env-id", code)).toBeNull();
  expect(machineInstallCommand("https://192.0.2.10", "env-id", "short")).toBeNull();
  expect(machineInstallCommand("https://192.0.2.10/", "env-id", code)).toBe(
    `curl -fsSL 'https://192.0.2.10/install-machine.sh' | sh -s -- 'https://192.0.2.10' 'env-id' '${code}'`,
  );
});

test("validates custom Runner IDs, reserved names, and auto-slugification", () => {
  expect(validateRunnerId("")).toBeUndefined();
  expect(validateRunnerId("   ")).toBeUndefined();
  expect(validateRunnerId("prod-mac-1")).toBeUndefined();
  expect(validateRunnerId("a")).toBeUndefined();
  expect(validateRunnerId("a".repeat(32))).toBeUndefined();

  expect(validateRunnerId("Prod-Mac")).toContain("lowercase");
  expect(validateRunnerId("prod_mac")).toContain("lowercase");
  expect(validateRunnerId("-leading")).toContain("lowercase");
  expect(validateRunnerId("a".repeat(33))).toContain("lowercase");

  for (const reserved of ["local", "probe", "ssh-config", "default", "new", "all"]) {
    expect(validateRunnerId(reserved)).toContain("reserved");
  }

  expect(validateRunnerName("Build Server")).toBeUndefined();
  expect(validateRunnerName("")).toBeDefined();
  expect(validateRunnerName("local")).toContain("reserved");
  expect(validateRunnerName(" LOCAL ")).toContain("reserved");

  expect(slugifyRunnerId("Build Server #1!")).toBe("build-server-1");
  expect(slugifyRunnerId("  Vaayne's MacBook Pro (M4 Max) - Home Office  ")).toBe(
    "vaayne-s-macbook-pro-m4-max-home",
  );
  expect(slugifyRunnerId("我的开发机")).toBe("");
  expect(slugifyRunnerId("Probe")).toBe("");
  expect(slugifyRunnerId("SSH Config")).toBe("");
  expect(slugifyRunnerId("Local")).toBe("");
});
