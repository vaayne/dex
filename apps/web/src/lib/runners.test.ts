import { expect, test } from "vite-plus/test";
import {
  detectSandboxPreset,
  runnerAttention,
  runnerBotHint,
  runnerKindBadge,
  runnerOptionLabel,
  formatSandboxDiskSummary,
  machineInstallCommand,
  tailcatCommand,
  tailcatInstallCommand,
  tailcatPath,
  slugifyRunnerId,
  validateRunnerId,
  validateRunnerName,
} from "./runners";

test("Runner attention distinguishes offline Machines, version mismatches, and SSH host key changes", () => {
  const latest = "v0.31.0";
  const machine = { kind: "runner", runner: { online: true, version: "v0.30.0" } } as const;
  const ssh = { kind: "ssh" } as const;

  expect(runnerAttention({ kind: "runner" }, latest)).toEqual({ label: "Offline", tone: "negative" });
  expect(runnerAttention(machine, latest)).toEqual({ label: "Manual update needed", tone: "notice" });
  expect(
    runnerAttention(
      {
        ...machine,
        runner: { ...machine.runner, canSelfUpdate: true },
      },
      latest,
    ),
  ).toEqual({ label: `Update to ${latest} needed`, tone: "notice" });
  expect(runnerAttention(machine, machine.runner.version)).toBeUndefined();
  expect(runnerAttention(machine, "dev")).toBeUndefined();
  expect(runnerAttention(ssh, latest, { ok: false })).toBeUndefined();
  expect(runnerAttention(ssh, latest, { ok: false, hostKeyChanged: true })).toEqual({
    label: "SSH host key changed",
    tone: "negative",
  });
});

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
  expect(validateRunnerId("prod-mac-1")).toBeUndefined();
  expect(validateRunnerId("Prod_Mac")).toContain("lowercase");
  expect(validateRunnerId("local")).toContain("reserved");
  expect(validateRunnerName(" LOCAL ")).toContain("reserved");
  expect(slugifyRunnerId("Build Server #1!")).toBe("build-server-1");
  expect(slugifyRunnerId("我的开发机")).toBe("");
  expect(slugifyRunnerId("Probe")).toBe("");
});

test("Tailcat uses stdin without a public Dex origin and rejects unsafe input", () => {
  const code = "A".repeat(26);
  expect(tailcatCommand("host", code, "tcExample")).toContain("enroll -tailcat");
  expect(tailcatCommand("host", code, "tcExample'")).toBeNull();
  expect(tailcatCommand("host", code, "")).toBeNull();
});

test("Tailcat shows only a confirmed live path", () => {
  expect(tailcatPath({ online: true, path: "direct" })).toBe("Direct UDP");
  expect(tailcatPath({ online: true, path: "derp" })).toBe("DERP relay");
  expect(tailcatPath({ online: true })).toBe("Path unknown");
  expect(tailcatPath({ online: false, path: "direct" })).toBeNull();
});

test("private installation pins the script and rejects shell syntax", () => {
  const issued = {
    code: "A".repeat(26),
    tailcatAddress: "tcExample",
    installerTag: "v1.2.3-rc.1",
    installerSHA256: "b".repeat(64),
  };

  const command = tailcatInstallCommand("host", issued)!;
  expect(command).toContain("/refs/tags/v1.2.3-rc.1/");
  expect(command).toContain(issued.installerSHA256);
  const download = command.split("printf")[0];
  expect(download).not.toContain(issued.code);
  expect(download).not.toContain(issued.tailcatAddress);

  for (const installerTag of [
    "dev",
    "main",
    "latest",
    "v0.0.0-dev",
    "v1.2.3';id;#",
    "v1.2.3-$(id)",
    "v1.2.3\n",
  ]) {
    expect(tailcatInstallCommand("host", { ...issued, installerTag })).toBeNull();
  }

  expect(tailcatInstallCommand("host", { ...issued, installerSHA256: "'" })).toBeNull();
});
