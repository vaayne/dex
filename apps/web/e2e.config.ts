import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig } from "e2e";
import { web } from "@e2e-dev/web";
import { mail } from "./tests/fixtures/mail.ts";

const fixtureBin = join(dirname(fileURLToPath(import.meta.url)), "tests", "fixtures", "bin");

export default defineConfig({
  services: { mail },
  targets: [
    {
      engine: web(),
      app: {
        url: process.env.APP_URL ?? "http://127.0.0.1:0",
        command: {
          executable: "go",
          args: [
            "run",
            "-tags",
            "dex_e2e",
            "./cmd/dex",
            "serve",
            "--host",
            "127.0.0.1",
            "--port",
            "{port}",
            "--data-dir",
            process.env.DEX_E2E_DATA_DIR || "apps/web/.e2e/data",
          ],
          cwd: "../..",
          env: ({ services }) => ({
            DEX_FAKE_MODEL: "1",
            DEX_E2E_SSH_STATE_DIR: "apps/web/.e2e/ssh",
            DEX_E2E_OAR_SCRIPT: "apps/web/tests/fixtures/oar-dexoar.mjs",
            DEX_E2E_MAIL_CA: services.mail.caPath,
            PATH: `${fixtureBin}:${process.env.PATH ?? ""}`,
          }),
          startupTimeout: 60000,
          log: ".e2e/logs/app.log",
        },
      },
    },
  ],
});
