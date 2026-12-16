#!/usr/bin/env node
import { createOarServer } from "./server.js";

const major = Number(process.versions.node.split(".")[0]);
if (!Number.isInteger(major) || major < 24) {
  process.stderr.write("oar-acp requires Node.js 24 or newer\n");
  process.exitCode = 1;
} else {
  const runtime = process.argv[2];
  if (!runtime || process.argv.length !== 3) {
    process.stderr.write("Usage: oar-acp <runtime>\n");
    process.exitCode = 1;
  } else {
    const adapter = createOarServer(runtime);
    let stopping = false;
    const stop = (): void => {
      if (stopping) return;
      stopping = true;
      void adapter.close().finally(() => process.exit(0));
    };
    process.once("SIGTERM", stop);
    process.once("SIGINT", stop);
    void adapter.server.closed.then(() => {
      if (!stopping) {
        stopping = true;
        process.exit(0);
      }
    });
  }
}
