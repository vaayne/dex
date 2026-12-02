import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createPluginSource,
  inspectPlugin,
  installPlugin,
  setBotPlugins,
  setPluginEnabled,
  setPluginSourceSecret,
} from "../src/api/generated/sdk.gen";

// A local notes tool with a Source config and a token. It reaches no network.
const notesManifest = {
  apiVersion: 1,
  name: "approvalnotes",
  version: "3.1.0",
  config: {
    schema: { type: "object", properties: { board: { type: "string" } } },
    secrets: ["token"],
  },
  trigger: { webhook: { maxBody: 4096 }, objects: ["note"], events: {} },
  tools: [
    {
      name: "post",
      description: "Post a note.",
      parameters: { type: "object", additionalProperties: false, properties: { body: { type: "string" } } },
    },
  ],
};

const notesScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  tools: { post({ args, config, secrets }) {
    return { content: "posted to " + config.board + " " + JSON.stringify(args.body) + (secrets.token ? " with the token" : "") };
  } },
};`;

// A policy that asks the Owner before each note.
const gateManifest = {
  apiVersion: 1,
  name: "approvalgate",
  version: "1",
  config: { schema: {}, secrets: [] },
  trigger: { webhook: { maxBody: 1024 }, objects: ["item"], events: {} },
  hooks: ["toolBefore"],
  toolBefore: { tools: ["approvalnotes_post"] },
};

const gateScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { toolBefore() { return { decision: "ask", reason: "Notes reach the whole team." }; } },
};`;

test("shows the full tool call before the Owner approves it", async ({ app, browser, screen }) => {
  const token = "browser-fixture-notes-token-0000000";
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  // Given a Bot with a notes tool on a Source with a token, and a policy that asks before each note.
  const { data: bot } = await createBot({
    client,
    body: { name: "Approval notes Bot", provider: "faux", modelId: "tool-retry", runnerId: "local" },
    throwOnError: true,
  });

  await installLocalPlugin(client, notesManifest.name, JSON.stringify(notesManifest), notesScript);
  await installLocalPlugin(client, gateManifest.name, JSON.stringify(gateManifest), gateScript);

  const { data: source } = await createPluginSource({
    client,
    path: { name: "approvalnotes" },
    body: { name: "Team notes", enabled: true, config: { board: "release" } },
    throwOnError: true,
  });

  await setPluginSourceSecret({
    client,
    path: { name: "approvalnotes", sourceId: source.id, secret: "token" },
    body: { value: token },
    throwOnError: true,
  });
  await setBotPlugins({
    client,
    path: { botId: bot.id },
    body: { plugins: ["approvalnotes"] },
    throwOnError: true,
  });

  // When the model posts a note whose whitespace matters. The e2e reader joins runs of spaces, so
  // this note keeps single spaces; the Go test checks runs of spaces.
  const body = " keep\ttab\nline\u2003em ";

  await app.open(`/b/${bot.id}`);
  await screen
    .getByRole("textbox", `Message ${bot.name}`, { exact: true })
    .fill(`approvalnotes_post ${JSON.stringify({ sourceId: source.id, body })}`);
  await screen.getByRole("button", "Send message", { exact: true }).tap();

  // Then the Session card shows the full call: the exact arguments, the Source, its config, and
  // the secret name, but not the secret.
  const card = screen.getByRole("region", "Question from the bot", { exact: true });
  await expect(card).toContainText("APPROVE TOOL CALL");
  const call = card.getByRole("region", "Full tool call", { exact: true });
  await expect(call).toBeVisible();
  const shown = (await call.textContent()) ?? "";
  // dex escapes the tab, the newline, and the em space, so the Owner sees each of them.
  expect(shown).toContain(String.raw`"body": " keep\ttab\nline\u2003em "`);
  expect(shown).toContain('"name": "Team notes"');
  expect(shown).toContain('"board": "release"');
  expect(shown).toContain('"token"');
  expect(shown).not.toContain(token);

  // When the Owner approves the shown call, it runs once with the exact arguments.
  await card.getByRole("button", /Allow approvalnotes_post once/).tap();
  await expect(screen.getByText(/posted to release .*keep.*with the token/)).toBeVisible();
  await expect(card).toHaveCount(0);
});

// installLocalPlugin installs and enables a plugin from a ZIP with the rights that dex shows.
async function installLocalPlugin(
  client: ReturnType<typeof createClient>,
  name: string,
  manifest: string,
  script: string,
) {
  const input = { package: pluginZip({ "plugin.json": manifest, "index.js": script }) };
  const { data: view } = await inspectPlugin({ client, body: input, throwOnError: true });

  await installPlugin({
    client,
    body: { ...input, digest: view.digest, permissions: view.permissions },
    throwOnError: true,
  });
  await setPluginEnabled({ client, path: { name }, body: { enabled: true }, throwOnError: true });
}

// pluginZip returns a ZIP of the files, stored without compression, as Base64.
function pluginZip(files: Record<string, string>): string {
  const local: Buffer[] = [];
  const central: Buffer[] = [];
  let offset = 0;

  for (const [name, text] of Object.entries(files)) {
    const fileName = Buffer.from(name);
    const data = Buffer.from(text);
    const crc = crc32(data);
    const header = Buffer.alloc(30);
    const entry = Buffer.alloc(46);

    header.writeUInt32LE(0x04034b50, 0);
    header.writeUInt16LE(20, 4);
    header.writeUInt16LE(0x21, 12);
    header.writeUInt32LE(crc, 14);
    header.writeUInt32LE(data.length, 18);
    header.writeUInt32LE(data.length, 22);
    header.writeUInt16LE(fileName.length, 26);

    entry.writeUInt32LE(0x02014b50, 0);
    entry.writeUInt16LE(20, 4);
    entry.writeUInt16LE(20, 6);
    entry.writeUInt16LE(0x21, 14);
    entry.writeUInt32LE(crc, 16);
    entry.writeUInt32LE(data.length, 20);
    entry.writeUInt32LE(data.length, 24);
    entry.writeUInt16LE(fileName.length, 28);
    entry.writeUInt32LE(offset, 42);

    local.push(header, fileName, data);
    central.push(entry, fileName);
    offset += header.length + fileName.length + data.length;
  }

  const directory = Buffer.concat(central);
  const end = Buffer.alloc(22);
  const count = Object.keys(files).length;

  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(count, 8);
  end.writeUInt16LE(count, 10);
  end.writeUInt32LE(directory.length, 12);
  end.writeUInt32LE(offset, 16);

  return Buffer.concat([...local, directory, end]).toString("base64");
}

function crc32(data: Buffer): number {
  let crc = 0xffffffff;

  for (const byte of data) {
    crc ^= byte;

    for (let bit = 0; bit < 8; bit++) crc = (crc >>> 1) ^ (0xedb88320 & -(crc & 1));
  }

  return (crc ^ 0xffffffff) >>> 0;
}
