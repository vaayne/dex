import { createHash, randomUUID } from "node:crypto";

// In-memory boundary adapter for the Dex plugin data API. It enforces the
// host's 1 MiB readText limit so chunking is exercised by the tests.
export function createFakeDex(options = {}) {
  const files = new Map();
  const dirs = new Set([""]);
  const calls = { fs: 0, fetch: 0, log: [] };
  const fetchHandler = options.fetch ?? (async () => {
    throw new Error("unexpected fetch");
  });

  const normalize = (path) => {
    if (typeof path !== "string") throw new Error("invalid path");
    const clean = path.replace(/^\/+/, "").replace(/\/+$/, "");
    if (clean.split("/").some((part) => part === "." || part === "..")) throw new Error("invalid path");
    return clean;
  };
  const parent = (path) => {
    const index = path.lastIndexOf("/");
    return index < 0 ? "" : path.slice(0, index);
  };
  const isUnder = (path, dir) => path === dir || path.startsWith(`${dir}/`);

  const ensureParent = (path) => {
    const dir = parent(path);
    if (!dirs.has(dir)) throw new Error(`missing directory ${dir}`);
  };

  const api = {
    calls,
    files,
    dirs,
    fs: {
      async readText(path) {
        calls.fs++;
        const key = normalize(path);
        if (!files.has(key)) throw new Error(`not found: ${key}`);
        const value = files.get(key);
        if (Buffer.byteLength(value, "utf8") > 1 << 20) throw new Error("plugin data file exceeds the read limit");
        return value;
      },
      async writeText(path, text) {
        calls.fs++;
        const key = normalize(path);
        if (Buffer.byteLength(text, "utf8") > 10 << 20) throw new Error("plugin data file exceeds the write limit");
        ensureParent(key);
        files.set(key, text);
        return null;
      },
      async readBytes() {
        throw new Error("readBytes is unused by the mail plugin tests");
      },
      async writeBytes() {
        throw new Error("writeBytes is unused by the mail plugin tests");
      },
      async list(path = ".") {
        calls.fs++;
        const dir = path === "." ? "" : normalize(path);
        if (!dirs.has(dir)) throw new Error(`not found: ${dir}`);
        const prefix = dir ? `${dir}/` : "";
        const out = [];
        for (const child of dirs) {
          if (child !== dir && isUnder(child, dir) && !child.slice(prefix.length).includes("/")) {
            out.push({ path: child, size: 0, updatedAt: new Date().toISOString(), isDir: true });
          }
        }
        for (const [file, value] of files) {
          if (isUnder(file, dir) && !file.slice(prefix.length).includes("/")) {
            out.push({ path: file, size: Buffer.byteLength(value, "utf8"), updatedAt: new Date().toISOString(), isDir: false });
          }
        }
        out.sort((a, b) => a.path.localeCompare(b.path));
        return out;
      },
      async stat(path) {
        calls.fs++;
        const key = normalize(path);
        if (files.has(key)) return { path: key, size: Buffer.byteLength(files.get(key), "utf8"), updatedAt: new Date().toISOString(), isDir: false };
        if (dirs.has(key)) return { path: key, size: 0, updatedAt: new Date().toISOString(), isDir: true };
        throw new Error(`not found: ${key}`);
      },
      async mkdir(path) {
        calls.fs++;
        const dir = normalize(path);
        if (!dir) return null;
        const parts = dir.split("/");
        let current = "";
        for (const part of parts) {
          current = current ? `${current}/${part}` : part;
          dirs.add(current);
        }
        return null;
      },
      async remove(path, { recursive = false } = {}) {
        calls.fs++;
        const key = normalize(path);
        if (files.has(key)) {
          files.delete(key);
          return null;
        }
        if (!dirs.has(key)) throw new Error(`not found: ${key}`);
        for (const [file] of files) {
          if (isUnder(file, key)) {
            if (!recursive && file !== key) throw new Error("directory not empty");
            files.delete(file);
          }
        }
        for (const dir of [...dirs]) {
          if (dir !== key && isUnder(dir, key)) dirs.delete(dir);
        }
        dirs.delete(key);
        return null;
      },
    },
    crypto: {
      async hash(algo, data) {
        return createHash(algo).update(data, "utf8").digest("hex");
      },
      async randomUUID() {
        return randomUUID();
      },
    },
    log: {
      info: async (message, fields) => { calls.log.push({ level: "info", message, fields }); return true; },
      warn: async (message, fields) => { calls.log.push({ level: "warn", message, fields }); return true; },
      error: async (message, fields) => { calls.log.push({ level: "error", message, fields }); return true; },
    },
    async fetch(request) {
      calls.fetch++;
      return await fetchHandler(request, calls);
    },
  };
  return api;
}

export function installFakeDex(fake) {
  globalThis.dex = fake;
  return fake;
}
