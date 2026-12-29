import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import {
  cpSync,
  copyFileSync,
  mkdtempSync,
  mkdirSync,
  writeFileSync,
  symlinkSync,
  rmSync,
  existsSync,
  renameSync,
  readFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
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
        PATH: [join(home, "oar/npm/bin"), join(home, "shims"), bin].join(":"),
        OAR_DATA_DIR: join(home, "oar"),
        npm_config_offline: "true",
        npm_config_update_notifier: "false",
      };
      // Bypass the mise wrapper. It needs Bash and runs reshim after global installs.
      const npm = join(dirname(process.execPath), "../lib/node_modules/npm/bin/npm-cli.js");
      const cli =
        '#!/bin/sh\ncase "$1" in --help) echo "bottega — fixture";; *) echo 0.3.1;; esac\n';
      function pack(name, body) {
        writeFileSync(join(home, "cli"), body, { mode: 0o755 });
        writeFileSync(
          join(home, "package.json"),
          JSON.stringify({
            name: "@botiverse/" + name,
            version: "0.3.1",
            files: ["cli"],
            bin: { [name]: "cli" },
          }),
        );
        execFileSync(npm, ["pack", "--ignore-scripts"], { cwd: home, env, stdio: "pipe" });
      }
      pack("bottega", cli);
      writeFileSync(
        join(bin, "npm"),
        `#!/bin/sh
case "$1" in
--version) echo 11.0.0 ;;
prefix) echo ${process.platform === "linux" ? "/sys" : "/System"} ;;
install) /bin/sleep 0.3; exec "${npm}" install -g --prefix "$OAR_DATA_DIR/npm/packages" "$HOME/botiverse-bottega-0.3.1.tgz" ;;
uninstall) exec "${npm}" "$@" ;;
*) exit 1;;
esac
`,
        { mode: 0o755 },
      );
      copyFileSync(new URL("./dist/dex-oar.mjs", import.meta.url), join(home, "daemon.mjs"));
      writeFileSync(
        join(home, "offline.mjs"),
        "globalThis.fetch = async () => Response.json({version:'1.0.0'});",
      );
      const child = spawn(process.execPath, ["--import", "./offline.mjs", "daemon.mjs"], {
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
        installSibling() {
          const prefix = join(home, "oar/npm/packages");
          pack("sibling", "#!/bin/sh\necho sibling-ok\n");
          execFileSync(
            npm,
            [
              "install",
              "--global",
              "--ignore-scripts",
              "--prefix",
              prefix,
              join(home, "botiverse-sibling-0.3.1.tgz"),
            ],
            { cwd: home, env, stdio: "pipe" },
          );
          return join(prefix, "bin/sibling");
        },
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
    assert.equal((await a.call("runtime.upgrade", { runtimeId: "pi" })).result.kind, "busy");
    assert.equal((await install).result.kind, "installed");
    // Then the second Runner stays unchanged.
    assert.ok(a.events.some((e) => e.kind === "install_progress"));
    assert.equal((await b.probe()).installation.kind, "not_found");
    let row = await a.probe();
    const pkg = join(a.home, "oar/npm/packages/lib/node_modules/@botiverse/bottega");
    for (const file of [join(pkg, "cli"), join(pkg, "package.json"), pkg]) {
      renameSync(file, file + ".old");
      cpSync(file + ".old", file, { recursive: true });
      assert.equal(
        (await a.call("runtime.uninstall", { target: row.target })).result.kind,
        "unsupported",
      );
      const fresh = await a.probe();
      assert.notEqual(fresh.target, row.target);
      row = fresh;
      rmSync(file + ".old", { recursive: true });
    }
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
      ["opencode", "OpenCode command line interface", "1.18.30", []],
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
      if (actions.includes("upgrade")) {
        assert.ok(snapshot.target);
        const command = snapshot.installation.command;
        renameSync(command, command + ".old");
        copyFileSync(command + ".old", command);
        assert.equal(
          (await b.call("runtime.upgrade", { runtimeId, target: snapshot.target })).result.kind,
          "unsupported",
        );
      }
    }
    // A fixed shim can switch between two copies with the same version.
    const runtimeId = "opencode";
    const command = join(b.home, "bin", runtimeId);
    const marker = join(b.home, "upgraded");
    const selected = join(b.home, "selected");
    const shim = join(b.home, "shims", runtimeId);
    mkdirSync(dirname(shim));
    for (const copy of ["A", "B"]) {
      writeFileSync(
        join(b.home, copy),
        `#!/bin/sh
case "$1" in
--help) echo "OpenCode command line interface";;
upgrade) echo "${copy}" > "$HOME/upgraded";;
*) echo "opencode v2.2.7";;
esac
`,
        { mode: 0o755 },
      );
    }
    writeFileSync(shim, '#!/bin/sh\nread copy < "$HOME/selected"\nexec "$HOME/$copy" "$@"\n', {
      mode: 0o755,
    });
    const probeOpenCode = async () => (await b.call("runtime.installation", { runtimeId }))[0];
    const upgrade = async (target) =>
      (await b.call("runtime.upgrade", { runtimeId, target })).result.kind;
    writeFileSync(selected, "A\n");
    const first = await probeOpenCode();
    writeFileSync(selected, "B\n");
    assert.equal(await upgrade(first.target), "unsupported");
    assert.equal(existsSync(marker), false);
    assert.equal(first.source, "shim");
    assert.ok(!first.actions.includes("upgrade"));
    assert.equal(first.target, undefined);
    rmSync(shim);
    rmSync(command);
    symlinkSync(join(b.home, "A"), command);
    const direct = await probeOpenCode();
    assert.equal(await upgrade(direct.target), "unchanged");
    assert.equal(readFileSync(marker, "utf8").trim(), "A");
    rmSync(marker);
    for (const file of [
      "shims/tool",
      ".volta/bin/tool",
      "Volta/bin/tool",
      "volta-shim",
      "mise",
      "asdf",
      "rtx.exe",
    ]) {
      const resolved = join(b.home, file);
      mkdirSync(dirname(resolved), { recursive: true });
      copyFileSync(join(b.home, "B"), resolved);
      rmSync(command);
      symlinkSync(resolved, command);
      const current = await probeOpenCode();
      assert.equal(current.source, "shim", file);
      assert.ok(!current.actions.includes("upgrade"));
      assert.equal(await upgrade(direct.target), "unsupported");
      assert.equal(existsSync(marker), false);
    }
    symlinkSync(join(b.home, "bin/bottega-test"), join(b.home, "shims/bottega"));
    writeFileSync(join(b.home, "bin/bottega-test"), b.cli, { mode: 0o755 });
    const checked = await b.probe();
    assert.equal(checked.source, "shim");
    assert.deepEqual(checked.actions, ["check"]);
    assert.equal((await b.call("runtime.check")).result.kind, "ok");
    rmSync(join(b.home, "shims/bottega"));
    const bundled = join(b.home, "node_modules/@botiverse/bottega");
    mkdirSync(bundled, { recursive: true });
    writeFileSync(join(bundled, "package.json"), JSON.stringify({ bin: "cli" }));
    writeFileSync(join(bundled, "cli"), "");
    const bundle = await b.probe();
    assert.equal(bundle.source, "bundled");
    assert.ok(!bundle.actions.includes("check"));
    assert.equal((await b.call("runtime.check")).result.kind, "unsupported");
    symlinkSync(new URL("./node_modules/.bin/pi", import.meta.url), join(a.home, "bin/pi"));
    const check = a.call("runtime.check", { runtimeId: "pi" });
    assert.equal((await a.call("runtime.check", { runtimeId: "pi" })).result.kind, "busy");
    const opening = a.call("session.open", { cwd: a.home, runtimeId: "pi", handleId: "pi-test" });
    assert.equal((await a.call("runtime.install", { runtimeId: "pi" })).result.kind, "busy");
    const pi = await opening;
    await check;
    assert.ok(pi.handleId);
    assert.equal((await a.call("runtime.install", { runtimeId: "pi" })).result.kind, "busy");
    await a.call("session.close", { handleId: pi.handleId });
    const script = join(a.home, "bin/npm");
    // A toolchain outside PATH must not authorize removal.
    const toolchain = join(a.home, "oar/toolchains/node/node-v24.0.0/bin");
    mkdirSync(toolchain, { recursive: true });
    renameSync(script, join(toolchain, "npm"));
    const withoutNpm = await a.probe();
    assert.equal(withoutNpm.source, "managed");
    assert.ok(!withoutNpm.actions.includes("uninstall"));
    assert.equal(
      (await a.call("runtime.uninstall", { target: row.target })).result.kind,
      "unsupported",
    );
    renameSync(join(toolchain, "npm"), script);
    const original = readFileSync(script);
    writeFileSync(script, "#!/bin/sh\nexit 42\n");
    assert.ok(!(await a.probe()).actions.includes("uninstall"));
    writeFileSync(
      script,
      '#!/bin/sh\nif [ "$1" = --version ]; then echo 11.0.0; else exit 42; fi\n',
    );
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
    // A lower-priority PATH copy and another package share the Runner before removal.
    const external = join(a.home, "bin/bottega");
    writeFileSync(external, a.cli.replace("0.3.1", "0.3.2"), { mode: 0o755 });
    const sibling = a.installSibling();
    function checkCopies() {
      assert.equal(execFileSync(external, ["--version"], { encoding: "utf8" }).trim(), "0.3.2");
      assert.equal(execFileSync(sibling, { encoding: "utf8" }).trim(), "sibling-ok");
    }
    checkCopies();
    row = await a.probe();
    const history = join(a.home, "history");
    writeFileSync(history, "keep");
    assert.equal(
      (await a.call("runtime.uninstall", { target: row.target })).result.kind,
      "uninstalled",
    );
    assert.equal(existsSync(launcher), false);
    assert.equal(
      existsSync(join(a.home, "oar/npm/packages/lib/node_modules/@botiverse/bottega")),
      false,
    );
    assert.equal(readFileSync(history, "utf8"), "keep");
    const fallback = await a.probe();
    assert.equal(fallback.source, "external");
    assert.equal(fallback.installation.command, external);
    assert.equal(
      (await a.call("runtime.uninstall", { target: row.target })).result.kind,
      "unsupported",
    );
    checkCopies();
  },
);
