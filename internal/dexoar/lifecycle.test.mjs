import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import {
  copyFileSync,
  mkdtempSync,
  mkdirSync,
  writeFileSync,
  symlinkSync,
  rmSync,
  existsSync,
  readFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import test from "node:test";

test(
  "Runner-local OAR install, progress, conflict, and verified removal",
  { skip: process.platform === "win32" },
  async (t) => {
    function runner() {
      const home = mkdtempSync(join(tmpdir(), "dex-runtime-"));
      const bin = join(home, "bin");
      mkdirSync(bin);
      symlinkSync(process.execPath, join(bin, "node"));
      const env = {
        HOME: home,
        PATH: bin + ":/usr/bin:/bin",
        OAR_DATA_DIR: join(home, "oar"),
        npm_config_offline: "true",
        npm_config_update_notifier: "false",
      };
      const npm = execFileSync("which", ["npm"], { encoding: "utf8" }).trim();
      const cli =
        '#!/bin/sh\ncase "$1" in --help) echo "bottega — fixture";; *) echo 0.3.1;; esac\n';
      writeFileSync(join(home, "cli"), cli, { mode: 0o755 });
      writeFileSync(
        join(home, "package.json"),
        JSON.stringify({
          name: "@botiverse/bottega",
          version: "0.3.1",
          files: ["cli"],
          bin: { bottega: "cli" },
        }),
      );
      execFileSync(npm, ["pack", "--ignore-scripts"], { cwd: home, env, stdio: "pipe" });
      writeFileSync(
        join(bin, "npm"),
        `#!/bin/sh
case "$1" in
prefix) echo ${process.platform === "linux" ? "/sys" : "/System"} ;;
install) sleep 0.3; exec "${npm}" install -g --prefix "$OAR_DATA_DIR/npm/packages" "$HOME/botiverse-bottega-0.3.1.tgz" ;;
uninstall) exec "${npm}" "$@" ;;
*) exit 1;;
esac
`,
        { mode: 0o755 },
      );
      copyFileSync(new URL("./dist/dex-oar.mjs", import.meta.url), join(home, "daemon.mjs"));
      const child = spawn(process.execPath, ["daemon.mjs"], {
        cwd: home,
        env,
        stdio: ["pipe", "pipe", "inherit"],
      });
      t.after(async () => {
        if (child.exitCode === null) {
          child.stdin.end();
          await once(child, "exit");
        }
        rmSync(home, { recursive: true, force: true });
      });
      const lines = createInterface({ input: child.stdout });
      const events = [];
      let seq = 0;
      function call(method, params = {}) {
        const id = ++seq;
        return new Promise((resolve, reject) => {
          function read(line) {
            const msg = JSON.parse(line);
            if (msg.id !== id) {
              if (msg.method) events.push(msg.params.event);
              return;
            }
            lines.off("line", read);
            if (msg.error) reject(Error(msg.error.message));
            else resolve(msg.result);
          }
          lines.on("line", read);
          child.stdin.write(
            JSON.stringify({
              id,
              method,
              params: { runtimeId: "bottega", handleId: "test", ...params },
            }) + "\n",
          );
        });
      }
      return {
        call,
        home,
        events,
        cli,
        probe: async () => (await call("runtime.installation"))[0],
      };
    }
    // Given two independent Runner homes with no vendor CLI.
    const a = runner(),
      b = runner();
    assert.ok((await a.call("ping")).runtimes.includes("bottega"));
    assert.equal((await a.probe()).installation.kind, "not_found");
    // When the first Runner installs the local package twice.
    const install = a.call("runtime.install");
    assert.equal((await a.call("runtime.install")).result.kind, "busy");
    assert.equal((await install).result.kind, "installed");
    // Then the second Runner stays unchanged.
    assert.ok(a.events.some((e) => e.kind === "install_progress"));
    assert.equal((await b.probe()).installation.kind, "not_found");
    const row = await a.probe();
    assert.equal(row.source, "managed");
    assert.ok(row.actions.includes("check"));
    assert.ok(!row.actions.includes("upgrade"));
    assert.ok(row.actions.includes("uninstall"));
    assert.equal(
      (await a.call("runtime.uninstall", { target: "stale" })).result.kind,
      "unsupported",
    );
    assert.equal((await a.probe()).source, "managed");
    for (const [runtimeId, help, version, actions] of [
      ["opencode", "OpenCode command line interface", "opencode v2.2.7", ["upgrade"]],
      ["dsh", "DeepSeek Harness", "9.9.9", []],
    ]) {
      writeFileSync(
        join(b.home, "bin", runtimeId),
        `#!/bin/sh\ncase "$1" in --help) echo "${help}";; *) echo "${version}";; esac\n`,
        { mode: 0o755 },
      );
      const [snapshot] = await b.call("runtime.installation", { runtimeId });
      assert.equal(snapshot.installation.kind, "available");
      assert.deepEqual(snapshot.actions, actions);
    }
    symlinkSync(new URL("./node_modules/.bin/pi", import.meta.url), join(a.home, "bin/pi"));
    const opening = a.call("session.open", { cwd: a.home, runtimeId: "pi", handleId: "pi-test" });
    assert.equal((await a.call("runtime.install", { runtimeId: "pi" })).result.kind, "busy");
    const pi = await opening;
    assert.ok(pi.handleId);
    assert.equal((await a.call("runtime.install", { runtimeId: "pi" })).result.kind, "busy");
    await a.call("session.close", { handleId: pi.handleId });
    const script = join(a.home, "bin/npm");
    const original = readFileSync(script);
    writeFileSync(script, "#!/bin/sh\nexit 42\n");
    await assert.rejects(a.call("runtime.uninstall", { target: row.target }));
    writeFileSync(script, original);
    assert.equal((await a.probe()).source, "managed");
    const launcher = join(a.home, "oar/npm/bin/bottega");
    const originalLauncher = readFileSync(launcher);
    writeFileSync(launcher, a.cli);
    assert.equal(
      (await a.call("runtime.uninstall", { target: row.target })).result.kind,
      "unsupported",
    );
    assert.equal(readFileSync(launcher, "utf8"), a.cli);
    writeFileSync(launcher, originalLauncher);
    const history = join(a.home, "history");
    writeFileSync(history, "keep");
    assert.equal(
      (await a.call("runtime.uninstall", { target: row.target })).result.kind,
      "uninstalled",
    );
    assert.equal((await a.probe()).installation.kind, "not_found");
    assert.equal(readFileSync(history, "utf8"), "keep");
    const external = join(a.home, "bin/bottega");
    writeFileSync(external, a.cli, { mode: 0o755 });
    assert.equal((await a.probe()).source, "external");
    assert.equal(
      (await a.call("runtime.uninstall", { target: row.target })).result.kind,
      "unsupported",
    );
    assert.ok(existsSync(external));
  },
);
