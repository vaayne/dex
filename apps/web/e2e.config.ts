import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import type { E2EConfig } from "e2e";
import { web } from "@e2e-dev/web";

const fixtureBin = join(dirname(fileURLToPath(import.meta.url)), "tests", "fixtures", "bin");

const binary = process.env.DEX_E2E_BINARY;
const token = process.env.APP_URL ? undefined : process.env.DEX_E2E_TOKEN;

const baseEnv = {
  DEX_FAKE_MODEL: "1",
  DEX_E2E_SSH_STATE_DIR: "apps/web/.e2e/ssh",
  DEX_E2E_OAR_SCRIPT: "apps/web/tests/fixtures/oar-dexoar.mjs",
  PATH: `${fixtureBin}:${process.env.PATH ?? ""}`,
};

const appEnv = token ? { ...baseEnv, DEX_TOKEN: token } : baseEnv;

export default {
  targets: [
    {
      engine: web(token ? { headers: { authorization: `Bearer ${token}` } } : {}),
      app: {
        url: process.env.APP_URL ?? "http://127.0.0.1:0",
        command: {
          executable: binary || "go",
          args: [
            ...(binary ? [] : ["run", "-tags", "dex_e2e", "./cmd/dex"]),
            "serve",
            "--host",
            "127.0.0.1",
            "--port",
            "{port}",
            "--data-dir",
            process.env.DEX_E2E_DATA_DIR || "apps/web/.e2e/data",
          ],
          cwd: "../..",
          env: appEnv,
          startupTimeout: 60000,
          log: ".e2e/logs/app.log",
        },
      },
    },
  ],
} satisfies E2EConfig;
