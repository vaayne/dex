import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { once } from "node:events";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { basename, join, resolve } from "node:path";

const contentType = { "content-type": "application/json" };

/** A local MCP server with an OAuth issuer that approves every request. No real service. */
async function localOAuthServer(dex: string): Promise<{ server: Server; url: string }> {
  const server = createServer((request, response) => {
    const origin = `http://${request.headers.host}`;
    const url = new URL(request.url ?? "/", origin);
    const json = (body: string) => response.writeHead(200, contentType).end(body);

    switch (url.pathname) {
      case "/mcp": {
        if (request.headers.authorization !== "Bearer hub-fixture-grant") {
          response
            .writeHead(401, { "www-authenticate": `Bearer resource_metadata="${origin}/resource"` })
            .end();
          break;
        }

        if (request.method !== "POST") {
          response.writeHead(405).end();
          break;
        }

        request.setEncoding("utf8");
        let body = "";

        request.on("data", (chunk: string) => {
          body += chunk;
        });
        request.on("end", () => {
          const rpc: { id?: number; method: string } = JSON.parse(body);

          if (rpc.id === undefined) {
            response.writeHead(202).end();

            return;
          }

          json(
            JSON.stringify({
              jsonrpc: "2.0",
              id: rpc.id,
              result:
                rpc.method === "initialize"
                  ? {
                      protocolVersion: "2025-11-25",
                      capabilities: { tools: {} },
                      serverInfo: { name: "hub fixture", version: "1" },
                    }
                  : { tools: [] },
            }),
          );
        });
        break;
      }

      case "/resource":
        json(JSON.stringify({ resource: `${origin}/mcp`, authorization_servers: [origin] }));
        break;
      case "/.well-known/oauth-authorization-server":
        json(
          JSON.stringify({
            issuer: origin,
            authorization_endpoint: `${origin}/authorize`,
            token_endpoint: `${origin}/token`,
            registration_endpoint: `${origin}/clients`,
            response_types_supported: ["code"],
            code_challenge_methods_supported: ["S256"],
          }),
        );
        break;
      case "/clients":
        if (request.method !== "POST") {
          response.writeHead(405).end();
          break;
        }

        response.writeHead(201, contentType).end(
          JSON.stringify({
            client_id: "hub-client",
            redirect_uris: [dex + "/mcp/oauth/callback"],
            token_endpoint_auth_method: "none",
          }),
        );
        break;
      case "/authorize": {
        const callback = new URL(url.searchParams.get("redirect_uri") ?? "/", dex);

        if (callback.origin !== dex) {
          response.writeHead(400).end();
          break;
        }

        callback.search = new URLSearchParams({
          state: url.searchParams.get("state") ?? "",
          code: "ok",
        }).toString();
        response.writeHead(302, { location: callback.href }).end();
        break;
      }

      case "/token":
        json(JSON.stringify({ access_token: "hub-fixture-grant", token_type: "Bearer" }));
        break;
      default:
        response.writeHead(404).end();
    }
  });

  server.listen(0, "127.0.0.1");
  await once(server, "listening");

  // SAFETY: The TCP server already emitted listening, so Node returns a socket address.
  const { port } = server.address() as AddressInfo;

  return { server, url: `http://127.0.0.1:${port}/mcp` };
}

async function createBot(dex: string, name: string, modelId = "echo") {
  const created = await fetch(`${dex}/api/bots`, {
    method: "POST",
    headers: contentType,
    body: JSON.stringify({ name, provider: "faux", modelId, thinkingLevel: "off" }),
  });

  if (!created.ok) throw new Error(`Could not create a test bot (${created.status})`);

  const { id }: { id: string } = await created.json();

  return id;
}

test("keeps Board and Integrations above Bots and Settings in the fixed footer", async ({
  app,
  browser,
  screen,
}) => {
  // Given a short desktop window, so the Bots list must scroll.
  await browser.setViewport({ width: 1280, height: 360 });
  await app.open("/b/default");

  // Workspace links sit at the top of the shell; Settings stays in the footer.
  const workspace = screen.getByRole("navigation", "Workspace", { exact: true });
  const footer = screen.getByRole("navigation", "Settings", { exact: true });

  await expect(workspace.getByRole("link", /^Board/)).toBeVisible();
  await expect(footer.getByRole("link", "Settings", { exact: true })).toBeVisible();

  const layout = await browser.evaluate(() => {
    const sidebar = document.getElementById("desktop-sidebar");
    const top = sidebar?.querySelector('nav[aria-label="Workspace"]');
    const bots = sidebar?.querySelector('nav[aria-label="Bots"]');
    const bottom = sidebar?.querySelector('nav[aria-label="Settings"]');

    return {
      topLabels: [...(top?.querySelectorAll("a") ?? [])].map((link) => link.textContent?.trim() ?? ""),
      footerLabels: [...(bottom?.querySelectorAll("a") ?? [])].map((link) => link.textContent?.trim() ?? ""),
      bottom: bottom?.getBoundingClientRect().bottom ?? Infinity,
      height: window.innerHeight,
      botsScroll: bots?.parentElement ? getComputedStyle(bots.parentElement).overflowY : "",
      workspaceAboveBots:
        (top?.getBoundingClientRect().bottom ?? Infinity) <= (bots?.getBoundingClientRect().top ?? 0),
    };
  });

  expect(layout.topLabels).toEqual([expect.stringMatching(/^Board/), "Artifacts", "Integrations"]);
  expect(layout.footerLabels).toEqual(["Settings"]);
  expect(layout.workspaceAboveBots).toBe(true);
  expect(layout.bottom <= layout.height).toBe(true);
  expect(layout.botsScroll).toBe("auto");

  // Integrations opens in MCP mode. The Skills control opens the other directory.
  await workspace.getByRole("link", "Integrations", { exact: true }).tap();
  await expect(browser).toHaveURL("/integrations");
  await expect(screen.getByRole("heading", "Integrations", { exact: true })).toBeVisible();
  const tabs = screen.getByRole("group", "Integration section");
  await expect(tabs.getByRole("button")).toHaveCount(4);
  await expect(screen.getByRole("heading", "Skills", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("heading", "Tools", { exact: true })).toBeVisible();
  await expect.poll(() => browser.evaluate(() => document.activeElement?.textContent)).toBe("Tools");
  await screen.getByRole("button", "Skills", { exact: true }).tap();
  await expect(screen.getByRole("heading", "Skills", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "Tools", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("combobox")).toHaveCount(0);
  await expect(screen.getByRole("heading", "Events", { exact: true })).toHaveCount(0);

  // A global page has no Bot actions.
  await expect(screen.getByRole("button", "More", { exact: true })).toHaveCount(0);

  // Chat returns to the Bots tab. The four root destinations are available there.
  await browser.setViewport({ width: 390, height: 640 });
  await app.open("/b/default");
  const primaryTabs = screen.getByRole("navigation", "Primary navigation");
  await expect(primaryTabs).toBeHidden();
  await screen.getByRole("link", "Back to Bots").tap();
  await expect(primaryTabs.getByRole("link", /^Board/)).toBeVisible();
  await expect(primaryTabs.getByRole("link", "Integrations", { exact: true })).toBeVisible();
  await expect(primaryTabs.getByRole("link", /^Settings/)).toBeVisible();

  // On the narrow window, Add MCP server fits without clipped choices, even with Advanced options open.
  await app.open("/integrations?bot=default");
  await screen.getByRole("button", "Add Tool", { exact: true }).tap();
  await screen.getByRole("button", "Connect MCP Server", { exact: true }).tap();

  const dialog = screen.getByRole("dialog", "Add MCP server");

  await dialog.getByRole("button", "Browser OAuth", { exact: true }).tap();
  await dialog.getByRole("button", "Advanced options", { exact: true }).tap();
  await expect(dialog.getByLabel("Client ID", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("button", "No authentication", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("button", "Add server", { exact: true })).toBeVisible();

  const fit = await browser.evaluate(() => {
    const box = document.querySelector('[role="dialog"]');
    const segments = [...(box?.querySelectorAll("[aria-pressed]") ?? [])];

    return {
      overflow: box ? box.scrollWidth - box.clientWidth : -1,
      right: box?.getBoundingClientRect().right ?? Infinity,
      width: window.innerWidth,
      clipped: segments.filter((item) => item.scrollWidth > item.clientWidth).length,
    };
  });

  expect(fit).toEqual({ overflow: 0, right: fit.right, width: 390, clipped: 0 });
  expect(fit.right <= fit.width).toBe(true);
});

test("saves Shared, Main and Work together and discards later edits", async ({ app, browser, screen }) => {
  await app.open("/");

  const dex = new URL(await browser.url()).origin;
  const id = await createBot(dex, `Instructions ${Date.now()}`);
  const labels = ["Shared", "Main", "Work"];
  const field = (name: string) => screen.getByRole("textbox", name + " instructions");

  try {
    await app.open(`/b/${id}/bot#instructions`);
    await field("Shared").fill("Shared marker");
    await field("Main").fill("Main marker");
    await field("Work").fill("Work marker");
    await screen.getByRole("button", "Save instructions").click();
    await expect(screen.getByText("Instructions saved. They apply from the next message.")).toBeVisible();
    await browser.reload();
    await Promise.all(labels.map((name) => expect(field(name)).toHaveValue(name + " marker")));
    await field("Main").fill("draft");
    await screen.getByRole("button", "Discard draft").click();
    await expect(field("Main")).toHaveValue("Main marker");

    await field("Main").fill("New Main");
    await field("Work").fill("temporary");
    await field("Work").fill("Work marker");
    const url = dex + "/api/bots/" + id;
    const bot = await (await fetch(url)).json();

    const update = await fetch(url, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ...bot, instructions: "External Shared", workInstructions: "External Work" }),
    });

    expect(update.ok).toBe(true);
    await expect(field("Shared")).toHaveValue("External Shared");
    await screen.getByRole("button", "Save instructions").click();
    await expect(screen.getByText("Instructions saved. They apply from the next message.")).toBeVisible();
    await browser.reload();
    await expect(field("Main")).toHaveValue("New Main");
    await expect(field("Work")).toHaveValue("External Work");
  } finally {
    await fetch(`${dex}/api/bots/${id}`, { method: "DELETE" });
  }
});

test("keeps a cleared Main instruction when Work changes during a save", async ({ app, browser, screen }) => {
  await app.open("/");

  const dex = new URL(await browser.url()).origin;
  const id = await createBot(dex, `Pending ${Date.now()}`);
  const release = Promise.withResolvers<void>();
  const main = screen.getByRole("textbox", "Main instructions");
  const work = screen.getByRole("textbox", "Work instructions");
  const save = screen.getByRole("button", "Save instructions");

  try {
    await app.open(`/b/${id}/bot#instructions`);
    await browser.route(`**/api/bots/${id}`, async (route) => {
      if (route.request.method === "PUT") await release.promise;

      await route.continue();
    });
    await main.fill("First Main");
    await save.click();
    await expect(save).toBeDisabled();
    await main.fill("");
    await work.fill("Later Work");
    release.resolve();
    await expect(screen.getByText(/Your later edits are still/)).toBeVisible();
    await expect(main).toHaveValue("");
    await screen.getByRole("textbox", "Shared instructions").fill("temporary");
    await screen.getByRole("textbox", "Shared instructions").fill("");
    await save.click();
    await expect(screen.getByText("Instructions saved. They apply from the next message.")).toBeVisible();
    await browser.reload();
    await expect(main).toHaveValue("");
    await expect(work).toHaveValue("Later Work");
  } finally {
    release.resolve();
    await fetch(`${dex}/api/bots/${id}`, { method: "DELETE" });
  }
});

test("shows an unsaved instructions draft on the mobile Bot menu", async ({ app, browser, screen }) => {
  await app.open("/");

  const dex = new URL(await browser.url()).origin;
  const name = `Menu ${Date.now()}`;
  const id = await createBot(dex, name);

  try {
    // Given a Bot with unsaved instructions on a narrow window.
    await browser.setViewport({ width: 390, height: 720 });
    await app.open(`/b/${id}/bot`);
    await screen.getByRole("textbox", "Shared instructions").fill("Unsaved draft from the menu test");
    // Use the header Back link to keep the draft in the running app.
    await screen.getByRole("link", "Back", { exact: true }).tap();
    await expect(browser).toHaveURL(`/b/${id}`);

    // The phone header has no Session artifacts button; More names the unsaved draft on Bot settings.
    const artifacts = browser.locator("main").getByRole("button", "Session artifacts", { exact: true });
    await expect(artifacts).toHaveCount(0);
    await screen.getByRole("button", "More", { exact: true }).tap();
    await expect(screen.getByRole("menuitem", /Bot settings.*Unsaved draft/)).toBeVisible();
  } finally {
    await fetch(`${dex}/api/bots/${id}`, { method: "DELETE" });
  }
});

test("adds Bot-only and shared MCP servers and authorizes the shared server", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");

  const dex = new URL(await browser.url()).origin;
  const { server, url } = await localOAuthServer(dex);
  const name = `Hub ${Date.now()}`;
  const id = await createBot(dex, name);
  const serverName = `hub_${Date.now() % 100000}`;
  // Holds the status read after a save. The finally block opens it even when a step fails.
  const statusGate = Promise.withResolvers<void>();
  const held = Promise.withResolvers<void>();

  try {
    // An old Bot parameter does not select a Bot. A target on the dialog does.
    await app.open(`/integrations?bot=${id}`);
    await expect(screen.getByRole("heading", "Tools", { exact: true })).toBeVisible();
    // Browsing presets reveals the category picker. The dialog owns the Bot picker.
    await expect(screen.getByRole("combobox")).toHaveCount(0);
    await screen.getByRole("button", /^Browse official presets/).tap();
    await expect(screen.getByRole("combobox")).toHaveCount(1);
    await expect(screen.getByRole("combobox", "MCP category", { exact: true })).toHaveCount(1);
    await screen.getByRole("button", "Add Tool", { exact: true }).tap();
    await screen.getByRole("button", "Connect MCP Server", { exact: true }).tap();

    let dialog = screen.getByRole("dialog", "Add MCP server");

    await expect(dialog.getByRole("option", "Shared (all Bots)", { exact: true })).toHaveCount(1);
    await expect(dialog.getByLabel("Target", { exact: true })).toHaveValue("");
    await dialog.getByLabel("Target", { exact: true }).selectOption({ value: id });
    await expect(dialog.getByRole("button", "No authentication", { exact: true })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await expect(dialog.getByRole("button", "Advanced options", { exact: true })).toHaveCount(0);
    await expect(dialog.getByLabel("Client ID", { exact: true })).toHaveCount(0);

    // When the owner types a pre-registered client under OAuth, and then chooses No authentication.
    await dialog.getByLabel("Name", { exact: true }).fill(`${serverName}_open`);
    await dialog.getByLabel("Server URL", { exact: true }).fill(url.replace(/\/mcp$/, "/open"));
    await dialog.getByRole("button", "Browser OAuth", { exact: true }).tap();

    let advanced = dialog.getByRole("button", "Advanced options", { exact: true });

    await expect(advanced).not.toBeExpanded();
    await expect(dialog.getByLabel("Client ID", { exact: true })).toHaveCount(0);
    await advanced.tap();
    await expect(advanced).toBeExpanded();
    await dialog.getByLabel("Client ID", { exact: true }).fill("typed-client");
    await dialog.getByRole("button", "No authentication", { exact: true }).tap();
    await dialog.getByRole("button", "Add server", { exact: true }).tap();

    // Then the dialog says what happens next. The server has no authorization and is not live yet.
    let added = screen.getByRole("dialog", `Added ${serverName}_open`);

    await expect(added.getByText(/^Dex connects when this Bot starts or reloads\./)).toBeVisible();
    await expect(added.getByText("Starts with the bot", { exact: true })).toBeVisible();
    await expect(added.getByRole("button", /^Authorize/)).toHaveCount(0);
    await added.getByRole("button", "Done", { exact: true }).tap();
    await expect(screen.getByText(`${serverName}_open`, { exact: true })).toHaveCount(0);
    await app.open(`/b/${id}/integrations`);
    const botOnly = screen.getByRole("listitem").filter({ hasText: `${serverName}_open` });

    await expect(botOnly).toBeVisible();
    await expect(botOnly.getByText("Not authorized", { exact: true })).toHaveCount(0);
    await expect(botOnly.getByRole("button", "Authorize", { exact: true })).toHaveCount(0);

    // The Bot's Add link opens the global dialog with that Bot selected. Switch to Shared for OAuth.
    await screen.getByRole("link", "Add MCP server", { exact: true }).tap();
    const addUrl = new URL(await browser.url());

    expect(addUrl.pathname).toBe("/integrations");
    expect(addUrl.searchParams.get("section")).toBe("mcp");
    expect(addUrl.searchParams.get("target")).toBe(id);
    expect(addUrl.searchParams.get("add")).toBe("mcp");
    dialog = screen.getByRole("dialog", "Add MCP server");
    await expect(dialog.getByLabel("Target", { exact: true })).toHaveValue(id);
    await dialog.getByLabel("Target", { exact: true }).selectOption({ value: "" });
    await dialog.getByLabel("Name", { exact: true }).fill(serverName);
    await dialog.getByLabel("Server URL", { exact: true }).fill(url);
    await dialog.getByRole("button", "Browser OAuth", { exact: true }).tap();

    // An invalid vault name stays reported, and blocks saving, while Advanced options are closed.
    advanced = dialog.getByRole("button", "Advanced options", { exact: true });
    await advanced.tap();
    await dialog.getByLabel("Client secret vault name", { exact: true }).fill("not a name");
    await advanced.tap();
    await expect(
      dialog.getByText("Check Advanced options. Use a vault name: letters, digits, and _.", { exact: true }),
    ).toBeVisible();
    await expect(dialog.getByRole("button", "Add server", { exact: true })).toBeDisabled();
    await advanced.tap();
    await expect(dialog.getByLabel("Client secret vault name", { exact: true })).toHaveValue("not a name");
    await dialog.getByLabel("Client secret vault name", { exact: true }).fill("");
    await advanced.tap();

    // While the status read after the save is slow, the dialog confirms the save and waits for
    // the read. It makes no claim from the list cached before the save.
    const statusPath = "**/api/integrations";
    let holdStatus = true;

    await browser.route(statusPath, async (route) => {
      if (holdStatus && route.request.method === "GET") await statusGate.promise;

      await route.continue();
    });
    await dialog.getByRole("button", "Add server", { exact: true }).tap();
    added = screen.getByRole("dialog", `Added ${serverName}`);
    await expect(
      added.getByText("Saved as shared. Bots inherit it unless they override or disable it.", {
        exact: true,
      }),
    ).toBeVisible();
    await expect(added.getByText("Checking server status…", { exact: true })).toBeVisible();
    await expect(added.getByText(/is idle/)).toHaveCount(0);
    await expect(added.getByText("Not authorized", { exact: true })).toHaveCount(0);
    await expect(added.getByRole("button", "Authorize", { exact: true })).toHaveCount(0);
    holdStatus = false;
    statusGate.resolve();
    await browser.unroute(statusPath);

    // Then the read lists the stored server, and the next action is authorization. Saving does
    // not claim a connection.
    await expect(added.getByText("Checking server status…", { exact: true })).toHaveCount(0);
    await expect(added.getByText("Not authorized", { exact: true })).toBeVisible();
    await expect(added.getByText(/is idle/)).toHaveCount(0);
    await expect(added.getByText("Connected", { exact: true })).toHaveCount(0);

    // When the owner authorizes from the dialog while the start is slow, then the dialog stays
    // open: Done, Escape, the backdrop, and a second Authorize do nothing until it answers.
    const startPath = `**/api/integrations/mcp/${serverName}/oauth`;
    let starts = 0;

    await browser.route(startPath, async (route) => {
      starts += 1;
      await held.promise;
      await route.continue();
    });
    await added.getByRole("button", "Authorize", { exact: true }).tap();
    await expect(added.getByRole("button", "Starting…", { exact: true })).toBeDisabled();
    await expect(added.getByRole("button", "Done", { exact: true })).toBeDisabled();
    await added.press("Escape");
    await screen.tapAt({ x: 8, y: 8 });
    await expect(added).toBeVisible();
    await expect(added.getByRole("button", "Starting…", { exact: true })).toBeDisabled();

    // The shared callback returns to the global MCP section and reports the grant only.
    held.resolve();
    await expect(browser).toHaveURL("/integrations?section=mcp");
    const row = screen.getByRole("listitem").filter({ hasText: serverName });

    await expect(row.getByText("Authorized", { exact: true })).toBeVisible();
    await expect(row.getByText("Starts with the bot", { exact: true })).toHaveCount(0);
    await expect(row.getByText(/Connect(ed|ing)/)).toHaveCount(0);
    await expect(row.getByText("http", { exact: true })).toBeVisible();
    expect(starts).toBe(1);
    await browser.unroute(startPath);

    // A Bot shows the inherited server and links to the global section that manages it.
    await app.open(`/b/${id}/integrations`);

    const inherited = screen
      .getByRole("listitem")
      .filter({ hasText: serverName, hasNotText: `${serverName}_open` });

    await expect(inherited.getByText("Shared", { exact: true })).toBeVisible();
    await expect(inherited.getByText("Authorized", { exact: true })).toBeVisible();
    // Bot Settings does not change a shared entry. It links to the global page instead.
    await expect(inherited.getByRole("button", /authorize/i)).toHaveCount(0);
    await inherited.getByRole("link", "Manage in Integrations").tap();
    await expect(browser).toHaveURL("/integrations?section=mcp");
    await expect.poll(() => browser.evaluate(() => document.activeElement?.textContent)).toBe("Tools");
  } finally {
    held.resolve();
    statusGate.resolve();
    await fetch(`${dex}/api/bots/${id}`, { method: "DELETE" });
    server.close();
  }
});

test("switches directories without losing the target and searches all presets", async ({
  app,
  browser,
  screen,
}) => {
  // The add action takes priority over the requested section and owns focus.
  await app.open("/integrations?section=mcp&add=skill&target=default");
  const focus = () => browser.evaluate(() => document.activeElement?.id);

  await expect.poll(focus).toBe("skill-catalog-search");
  await expect(screen.getByRole("heading", "Skills", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Tools", { exact: true }).tap();
  await expect(browser).toHaveURL("/integrations?section=tools&target=default");
  await expect.poll(() => browser.evaluate(() => document.activeElement?.textContent)).toBe("Tools");
  await browser.keyboard.press("Tab");
  await expect.poll(focus).toBe("mcp-catalog-search");
  await screen.getByRole("button", /^Browse official presets/).tap();

  // Given official presets, when the Owner views the directory, then a known product shows its own
  // inline icon in its brand color, and another preset keeps its initial. Both tiles are decorative.
  const presetTile = (title: string) =>
    browser.evaluate((name: string) => {
      const tile = document
        .querySelector(`button[aria-label="Add ${name}"]`)
        ?.closest("li")?.firstElementChild;

      if (!(tile instanceof HTMLElement)) return null;

      const svg = tile.querySelector("svg");
      const paths = [...(svg?.querySelectorAll("path") ?? [])];
      const box = svg?.getBoundingClientRect();
      const fills = paths.map((path) => getComputedStyle(path).fill);
      const color = svg ? getComputedStyle(svg).fill : "";

      return {
        hidden: tile.getAttribute("aria-hidden"),
        text: tile.textContent,
        viewBox: svg?.getAttribute("viewBox") ?? "",
        size: box ? `${box.width}x${box.height}` : "",
        painted: fills.length > 0 && fills.every((fill) => fill === color),
        fill: fills,
        outline: paths.map((path) => path.getAttribute("d") ?? ""),
      };
    }, title);

  await expect.poll(async () => (await presetTile("Gmail"))?.viewBox).toBe("0 0 24 24");

  const gmail = await presetTile("Gmail");
  const drive = await presetTile("Google Drive");
  const icon = { hidden: "true", text: "", viewBox: "0 0 24 24", size: "20x20", painted: true };

  expect(gmail).toMatchObject({ ...icon, fill: ["rgb(234, 67, 53)"] });
  expect(drive).toMatchObject({ ...icon, fill: ["rgb(66, 133, 244)"] });
  expect(gmail?.outline).toHaveLength(1);
  expect(drive?.outline).toHaveLength(1);
  expect(gmail?.outline[0]).toMatch(/^M24 5\.457v13\.909/);
  expect(drive?.outline[0]).toMatch(/^M12\.01 1\.485c-2\.082/);
  expect(gmail?.outline).not.toEqual(drive?.outline);
  expect(await presetTile("Context7")).toEqual({
    hidden: "true",
    text: "C",
    viewBox: "",
    size: "",
    painted: false,
    fill: [],
    outline: [],
  });
  await expect(screen.getByRole("button", "Add Gmail", { exact: true })).toBeVisible();

  const calendar = screen.getByRole("button", "Add Google Calendar", { exact: true });
  const search = screen.getByLabel("Search tools", { exact: true });

  await screen.getByRole("combobox", "MCP category").selectOption({ value: "Work" });
  await expect(calendar).toHaveCount(0);
  await search.fill("Google Calendar");
  await expect(calendar).toBeVisible();
  await search.fill("");
  await screen.getByRole("combobox", "MCP category").selectOption({ value: "All" });
  await screen.getByRole("button", "View all Google Workspace presets", { exact: true }).tap();
  await expect(calendar).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.textContent))
    .toBe("Google Workspace");
  await screen.getByRole("combobox", "MCP category").selectOption({ value: "Configured" });
  await expect(calendar).toHaveCount(0);

  await app.open("/integrations?section=mcp&target=");
  await screen.getByRole("button", "Skills", { exact: true }).tap();
  await expect(browser).toHaveURL("/integrations?section=skills&target=");
});

test("returns focus to the MCP dialog trigger or the directory heading", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=mcp");

  const focusedLabel = () =>
    browser.evaluate(
      () => document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.textContent?.trim(),
    );

  const dialog = screen.getByRole("dialog", "Add MCP server");

  await screen.getByRole("button", /^Browse official presets/).click();
  await screen.getByRole("button", "Add Notion", { exact: true }).click();
  await dialog.getByRole("button", "Cancel", { exact: true }).click();
  await expect.poll(focusedLabel).toBe("Add Notion");
  await screen.getByRole("button", "Add Tool", { exact: true }).click();
  await screen.getByRole("button", "Connect MCP Server", { exact: true }).click();
  await dialog.press("Escape");
  await expect.poll(focusedLabel).toBe("Add Tool");
  await app.open("/integrations?add=mcp&target=default");
  await dialog.getByRole("button", "Cancel", { exact: true }).click();
  await expect(browser).toHaveURL("/integrations?target=default");
  await expect.poll(focusedLabel).toBe("Tools");
});

test("refreshes shared skills when returning to Integrations", async ({ app, browser, screen }) => {
  // Given a cached empty inventory, leave Integrations without reloading the app.
  await app.open("/integrations?section=skills");
  await expect(screen.getByText("No shared skills yet.", { exact: true })).toBeVisible();
  const { origin } = new URL(await browser.url());
  const dataDir = resolve(process.env.DEX_E2E_DATA_DIR || ".e2e/data");
  const health = await fetch(`${origin}/api/health`);
  const info: { dataDir: string } = await health.json();

  // Only write to the data directory configured for this test run.
  expect(info.dataDir).toBe(dataDir);
  const workspace = screen.getByRole("navigation", "Workspace", { exact: true });
  const footer = screen.getByRole("navigation", "Settings", { exact: true });

  await footer.getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/general");
  const store = join(dataDir, ".agents", "skills");

  await mkdir(store, { recursive: true });
  const skill = await mkdtemp(join(store, "refresh-"));

  try {
    // When a skill appears in the shared store, then the sidebar return shows it.
    await writeFile(join(skill, "SKILL.md"), "---\ndescription: Shared skill added during the test\n---\n");
    await workspace.getByRole("link", "Integrations", { exact: true }).tap();
    await screen.getByRole("button", "Skills", { exact: true }).tap();
    await expect(screen.getByText(basename(skill), { exact: true })).toBeVisible();
  } finally {
    await rm(skill, { recursive: true, force: true });
  }
});

test("does not redirect for an OAuth start after Back closes the add dialog", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations");
  const dex = new URL(await browser.url()).origin;
  const { server, url } = await localOAuthServer(dex);
  const name = `back_${Date.now()}`;
  const startPath = `${dex}/api/integrations/mcp/${name}/oauth`;
  const held = Promise.withResolvers<void>();
  let upstreamStatus = 0;

  try {
    // Given a new shared declaration and a successful start response that the browser cannot read yet.
    await screen.getByRole("button", "Add Tool", { exact: true }).tap();
    await screen.getByRole("button", "Connect MCP Server", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "Add MCP server");

    await dialog.getByLabel("Name", { exact: true }).fill(name);
    await dialog.getByLabel("Server URL", { exact: true }).fill(url);
    await dialog.getByRole("button", "Browser OAuth", { exact: true }).tap();
    const created = browser.waitForResponse(`${dex}/api/integrations/mcp`);

    await dialog.getByRole("button", "Add server", { exact: true }).tap();
    expect((await created).status).toBe(201);
    await browser.route(startPath, async (route) => {
      const response = await route.fetch();
      const body = await response.body();

      upstreamStatus = response.status;
      await held.promise;
      await route.fulfill({ status: response.status, headers: response.headers, body });
    });
    const added = screen.getByRole("dialog", `Added ${name}`);

    await added.getByRole("button", "Authorize", { exact: true }).tap();
    await expect.poll(() => upstreamStatus).toBe(200);

    // When Back unmounts the dialog before the response arrives, then the URL stays unchanged.
    await browser.back();
    await expect(browser).toHaveURL("/integrations");
    await expect(added).toHaveCount(0);
    const delivered = browser.waitForResponse(startPath);

    held.resolve();
    await (await delivered).body();
    const deadline = Date.now() + 750;
    let unexpectedUrl: string | undefined;

    await expect
      .poll(async () => {
        const current = await browser.url();

        if (current !== `${dex}/integrations`) unexpectedUrl ??= current;

        return unexpectedUrl ?? (Date.now() >= deadline ? current : undefined);
      })
      .toBe(`${dex}/integrations`);
  } finally {
    held.resolve();
    server.close();
  }
});

test("blocks an unavailable target and installs a skill in a new Bot Session", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?add=mcp&target=missing-bot");
  const mcp = screen.getByRole("dialog", "Add MCP server");

  await mcp.getByLabel("Name", { exact: true }).fill("not-saved");
  await mcp.getByLabel("Server URL", { exact: true }).fill("http://127.0.0.1:9/mcp");
  await expect(mcp.getByText("This Bot is not available. Choose a target.")).toBeVisible();
  await expect(mcp.getByRole("button", "Add server", { exact: true })).toBeDisabled();

  const { origin } = new URL(await browser.url());
  const botId = await createBot(origin, `Skill review ${Date.now()}`);

  try {
    // Given a Bot with a model, follow its Add skill link and choose a catalog result.
    await app.open(`/b/${botId}/skills`);
    await expect(browser).toHaveURL(`/b/${botId}/integrations?section=skills`);
    await expect.poll(() => browser.evaluate(() => document.activeElement?.textContent)).toBe("Skills");
    await screen.getByRole("link", "Add skill", { exact: true }).tap();
    const search = screen.getByLabel("Search skill catalog", { exact: true });
    await expect
      .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("id")))
      .toBe("skill-catalog-search");
    await search.fill("pdf");
    await screen.getByRole("button", "Load more skills", { exact: true }).tap();
    await expect(screen.getByText("PDF forms", { exact: true })).toBeVisible();
    await browser.route(
      "https://raw.githubusercontent.com/anthropics/skills/main/skills/pdf/SKILL.md",
      async (route) => {
        await route.fulfill({
          status: 200,
          contentType: "text/plain; charset=utf-8",
          body: "---\nname: pdf\n---\n\n# PDF tools\n\nExtract tables and text from PDF files.\n",
        });
      },
    );
    await screen.getByRole("button", "Install PDF tools", { exact: true }).tap();
    const skill = screen.getByRole("dialog", "Install PDF tools");
    await expect(skill.getByLabel("Target", { exact: true })).toHaveValue(botId);
    await expect(skill.getByLabel("Install level", { exact: true })).toHaveCount(0);
    await expect(skill.getByLabel("Directory name", { exact: true })).toHaveCount(0);
    await expect(skill.getByText("Extract tables and text from PDF files.", { exact: true })).toBeVisible();

    // When the Owner starts the install, then the new Session has the submitted review prompt.
    await skill.getByRole("button", "Start install", { exact: true }).tap();
    await expect(browser).toHaveURL(new RegExp(`/b/${botId}/s/\\d+$`));

    const sessionId = new URL(await browser.url()).pathname.split("/").at(-1);

    const readPrompt = async () => {
      const response = await fetch(
        `${origin}/api/bots/${botId}/sessions/${sessionId}/history?before=${Number.MAX_SAFE_INTEGER}`,
      );

      const history: { items?: { kind: string; text: string }[] } = await response.json();

      return history.items?.find((item) => item.kind === "user")?.text ?? "";
    };

    await expect.poll(readPrompt).toContain('"level":"agent"');
    const prompt = await readPrompt();
    expect(prompt).toContain("https://github.com/anthropics/skills/tree/main/skills/pdf");
    expect(prompt).toContain("Owner confirms in this Session");
    expect(prompt).toContain('"level":"agent"');
  } finally {
    await fetch(`${origin}/api/bots/${botId}`, { method: "DELETE" });
  }
});

test("prefills an official MCP preset and adds a registry server with a vault header", async ({
  app,
  browser,
  screen,
}) => {
  // Given an official preset and a local registry with a server that requires a secret header.
  await app.open("/integrations?section=mcp");
  const dex = new URL(await browser.url()).origin;
  const botId = await createBot(dex, `Registry ${Date.now()}`);

  try {
    // When the owner chooses a preset, then its name, endpoint and OAuth option are ready.
    await screen.getByRole("button", /^Browse official presets/).tap();
    await screen.getByRole("button", "Add Notion", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "Add MCP server");
    await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue("notion");
    await expect(dialog.getByLabel("Server URL", { exact: true })).toHaveValue("https://mcp.notion.com/mcp");
    await expect(dialog.getByRole("button", "Browser OAuth", { exact: true })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await dialog.getByLabel("Target", { exact: true }).selectOption({ value: botId });
    await dialog.getByRole("button", "Add server", { exact: true }).tap();
    const addedPreset = screen.getByRole("dialog", "Added notion");
    await expect(addedPreset.getByRole("button", "Authorize", { exact: true })).toBeVisible();
    await addedPreset.getByRole("button", "Done", { exact: true }).tap();
    await expect
      .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
      .toBe("Add Notion");

    // The Owner does not start OAuth. The only MCP endpoint contacted is local.
    await screen.getByLabel("Search tools", { exact: true }).fill("fixture");
    await screen.getByRole("button", "Search MCP Registry", { exact: true }).tap();
    await screen.getByRole("button", "Load more", { exact: true }).tap();
    await expect(screen.getByText("Local package fixture", { exact: true })).toBeVisible();
    await expect(screen.getByRole("button", "Add Local package fixture", { exact: true })).toHaveCount(0);
    await screen.getByRole("button", "Add Registry fixture", { exact: true }).tap();
    await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue("fixture-auth");
    await expect(dialog.getByLabel("Header 1 name", { exact: true })).toHaveValue("Authorization");
    await expect(dialog.getByRole("switch", "Header 1 secret", { exact: true })).toHaveAttribute(
      "aria-checked",
      "true",
    );
    await dialog.getByLabel("Target", { exact: true }).selectOption({ value: botId });
    const secret = "registry-secret-value";
    await dialog.getByLabel("Header 1 value", { exact: true }).fill(`Bearer ${secret}`);
    await dialog.getByRole("button", "Add server", { exact: true }).tap();
    await expect(screen.getByRole("dialog", "Added fixture-auth")).toBeVisible();

    // Then the declaration refers to the Bot vault, which lists the name and omits the value.
    const root = `${dex}/api/bots/${botId}`;
    const inventory = await (await fetch(`${root}/integrations`)).json();
    const saved = inventory.servers.find((server: { name: string }) => server.name === "fixture-auth");
    const reference = saved?.vaultReferences?.headers?.Authorization;
    expect(reference).toMatch(/^\$\{vault:MCP_[A-Za-z0-9_]+\}$/);
    const vault = await (await fetch(`${root}/vault`)).text();
    const entries: { name: string; scope: string }[] = JSON.parse(vault);
    const entry = entries.find((item) => item.name === reference.slice("${vault:".length, -1));
    expect(entry?.scope).toBe("agent");
    expect(vault).not.toContain(secret);
    expect(JSON.stringify(inventory)).not.toContain(secret);
  } finally {
    await fetch(`${dex}/api/bots/${botId}`, { method: "DELETE" });
  }
});

test("adds Google MCP presets with a registered client and reuses its vault secret", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=mcp");
  const dex = new URL(await browser.url()).origin;
  const botId = await createBot(dex, `Google client ${Date.now()}`, "tool");
  const root = `${dex}/api/bots/${botId}`;
  const clientId = "fixture.apps.googleusercontent.com";
  const secret = "google-fixture-client-secret";

  const gmailScope = ["gmail.readonly", "gmail.compose", "gmail.modify"]
    .map((part) => `https://www.googleapis.com/auth/${part}`)
    .join(" ");

  async function storedOAuth(name: string) {
    const created = await fetch(`${root}/sessions`, { method: "POST" });
    expect(created.status).toBe(201);
    const { id }: { id: number } = await created.json();

    const sent = await fetch(`${root}/sessions/${id}/messages`, {
      method: "POST",
      headers: contentType,
      body: JSON.stringify({
        id: crypto.randomUUID(),
        text: `mcp_server_get ${JSON.stringify({ name, level: "agent" })}`,
      }),
    });

    expect(sent.ok).toBe(true);

    const read = async () => {
      const response = await fetch(`${root}/sessions/${id}/history?before=${Number.MAX_SAFE_INTEGER}`);
      const history: { items: { kind: string; text?: string }[] } = await response.json();

      return (
        history.items
          .find((item) => item.kind === "assistant" && item.text?.startsWith("tool: {"))
          ?.text?.slice(6) ?? ""
      );
    };

    await expect.poll(read).toContain('"clientId"');
    const declaration = await read();
    expect(declaration).not.toContain(secret);

    const saved: { Config?: { oauth?: { clientId: string; clientSecret: string; scope: string } } } =
      JSON.parse(declaration);

    if (!saved.Config?.oauth) throw new Error(`Saved declaration has no OAuth settings: ${declaration}`);

    return saved.Config.oauth;
  }

  try {
    // Given a Google preset, the Owner needs a Web application client and a scope.
    await screen.getByRole("button", /^Browse official presets/).tap();
    await screen.getByRole("button", "Add Gmail", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "Add MCP server");
    const add = dialog.getByRole("button", "Add server", { exact: true });
    await expect(dialog.getByLabel("Server URL", { exact: true })).toHaveValue(
      "https://gmailmcp.googleapis.com/mcp/v1",
    );
    await expect(dialog.getByText(`${dex}/mcp/oauth/callback`, { exact: true })).toBeVisible();
    await expect(dialog.getByLabel("Scope", { exact: true })).toHaveValue(gmailScope);
    await expect(add).toBeDisabled();

    // When the Owner adds the client, then Dex saves the scopes and a Bot vault reference.
    await dialog.getByLabel("Target", { exact: true }).selectOption({ value: botId });
    await dialog.getByLabel("Client ID", { exact: true }).fill(clientId);
    await dialog.getByLabel("Client secret", { exact: true }).fill(secret);
    await add.tap();
    const gmail = screen.getByRole("dialog", "Added gmail");
    await expect(gmail.getByRole("button", "Authorize", { exact: true })).toBeVisible();
    await gmail.getByRole("button", "Done", { exact: true }).tap();
    const oauth = await storedOAuth("gmail");
    expect(oauth.clientId).toBe(clientId);
    expect(oauth.clientSecret).toMatch(/^vault:MCP_OAUTH_CLIENT_[a-f0-9]+$/);
    expect(oauth.scope).toBe(gmailScope);
    const secretName = oauth.clientSecret.slice("vault:".length);

    // A second preset can use this name without saving another copy of the secret.
    await screen.getByRole("button", "Add Google Drive", { exact: true }).tap();
    await dialog.getByLabel("Target", { exact: true }).selectOption({ value: botId });
    await dialog.getByLabel("Client ID", { exact: true }).fill(clientId);
    await dialog.getByRole("button", "Use existing vault secret", { exact: true }).tap();
    await dialog.getByLabel("Client secret vault name", { exact: true }).selectOption({ value: secretName });
    await add.tap();
    await expect(screen.getByRole("dialog", "Added google-drive")).toBeVisible();
    const drive = await storedOAuth("google-drive");
    expect(drive.clientSecret).toBe(oauth.clientSecret);
    expect(drive.scope).toBe(
      "https://www.googleapis.com/auth/drive.readonly https://www.googleapis.com/auth/drive.file",
    );
    const vault = await (await fetch(`${root}/vault`)).text();
    const entries: { name: string; scope: string }[] = JSON.parse(vault);
    expect(entries.flatMap((entry) => (entry.scope === "agent" ? [entry.name] : []))).toEqual([secretName]);
    expect(vault).not.toContain(secret);
  } finally {
    await fetch(root, { method: "DELETE" });
  }
});

test("keeps a saved MCP server confirmed when its status cannot load", async ({ app, browser, screen }) => {
  await app.open("/");

  const dex = new URL(await browser.url()).origin;
  const name = `Status ${Date.now()}`;
  const id = await createBot(dex, name);
  const serverName = `status_${Date.now() % 100000}`;
  let creates = 0;
  let failStatus = false;

  try {
    // Given a Bot whose status read can be made to fail. The server is never contacted.
    await browser.route(`**/api/bots/${id}/integrations/mcp`, async (route) => {
      if (route.request.method === "POST") creates += 1;

      await route.continue();
    });
    await browser.route(`**/api/bots/${id}/integrations`, async (route) => {
      if (failStatus && route.request.method === "GET") {
        await route.fulfill({ status: 500, json: { error: "status read failed in the test" } });

        return;
      }

      await route.continue();
    });
    await app.open(`/integrations?section=mcp&target=${id}&add=mcp`);

    // When the owner adds an OAuth server, and the status read after the save fails.

    const dialog = screen.getByRole("dialog", "Add MCP server");

    await dialog.getByLabel("Name", { exact: true }).fill(serverName);
    await dialog.getByLabel("Server URL", { exact: true }).fill("http://127.0.0.1:9/mcp");
    await dialog.getByRole("button", "Browser OAuth", { exact: true }).tap();
    failStatus = true;
    await dialog.getByRole("button", "Add server", { exact: true }).tap();

    // Then the dialog still confirms the save, says that the status is unknown, and makes no
    // claim about the connection or the Bot being idle.
    const added = screen.getByRole("dialog", `Added ${serverName}`);

    await expect(
      added.getByText(`Saved for ${name}. Other Bots do not change.`, { exact: true }),
    ).toBeVisible();
    await expect(added.getByText("Could not load the server status", { exact: true })).toBeVisible();
    await expect(added.getByText(/is idle/)).toHaveCount(0);
    await expect(added.getByText("Starts with the bot", { exact: true })).toHaveCount(0);
    await expect(added.getByText("Not authorized", { exact: true })).toHaveCount(0);
    await expect(added.getByRole("button", "Authorize", { exact: true })).toHaveCount(0);
    // The way to authorize stays clear: the Bot's Integrations page lists the server.
    await expect(added.getByRole("link", `Open ${name} Integrations`, { exact: true })).toHaveAttribute(
      "href",
      `/b/${id}/integrations`,
    );

    // When the read works again and the owner retries, then the stored server and its next action
    // show, without a second save.
    failStatus = false;
    await added.getByRole("button", "Try again", { exact: true }).tap();
    await expect(added.getByText("Not authorized", { exact: true })).toBeVisible();
    await expect(added.getByRole("button", "Authorize", { exact: true })).toBeEnabled();
    expect(creates).toBe(1);
    await added.getByRole("button", "Done", { exact: true }).tap();
    await expect(screen.getByRole("dialog", `Added ${serverName}`)).toHaveCount(0);
    await app.open(`/b/${id}/integrations`);
    await expect(screen.getByText(serverName, { exact: true })).toBeVisible();
  } finally {
    await fetch(`${dex}/api/bots/${id}`, { method: "DELETE" });
  }
});

test("inspects, toggles, edits, and deletes MCP servers in the Integrations workbench", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=mcp");
  const dex = new URL(await browser.url()).origin;
  const serverName = `manage_${Date.now() % 100000}`;
  const botId = await createBot(dex, `Manage MCP ${Date.now()}`);

  try {
    // Given a newly created shared MCP server.
    const created = await fetch(`${dex}/api/integrations/mcp`, {
      method: "POST",
      headers: contentType,
      body: JSON.stringify({ name: serverName, url: "http://127.0.0.1:9/mcp" }),
    });

    expect(created.status).toBe(201);
    await app.open("/integrations?section=mcp");
    await expect(screen.getByText(serverName, { exact: true })).toBeVisible();

    // Open the detail drawer, inspect URL, toggle off, edit URL, and re-enable.
    await screen.getByRole("button", `Inspect ${serverName}`, { exact: true }).tap();
    const drawer = screen.getByRole("dialog", serverName);
    await expect(drawer.getByText("http://127.0.0.1:9/mcp", { exact: true })).toBeVisible();

    const toggle = drawer.getByRole("switch", `Enable ${serverName}`, { exact: true });
    await expect(toggle).toBeChecked();
    await toggle.tap();
    await expect(toggle).not.toBeChecked();

    await drawer.getByRole("button", "Edit", { exact: true }).tap();
    await drawer.getByLabel("Server URL", { exact: true }).fill("http://127.0.0.1:10/mcp");
    await drawer.getByRole("button", "Save changes", { exact: true }).tap();
    await expect(drawer.getByText("http://127.0.0.1:10/mcp", { exact: true })).toBeVisible();

    await drawer.getByRole("switch", `Enable ${serverName}`, { exact: true }).tap();
    await expect(drawer.getByRole("switch", `Enable ${serverName}`, { exact: true })).toBeChecked();
    await drawer.getByRole("button", "Done", { exact: true }).tap();

    // Bot view inherits the shared server, can disable it locally, and restore inheritance.
    await app.open(`/b/${botId}/integrations?section=mcp`);
    await screen.getByRole("button", `Inspect ${serverName}`, { exact: true }).tap();
    const botDrawer = screen.getByRole("dialog", serverName);
    await botDrawer.getByRole("switch", `Enable ${serverName}`, { exact: true }).tap();
    await expect(botDrawer.getByRole("switch", `Enable ${serverName}`, { exact: true })).not.toBeChecked();
    await expect(botDrawer.getByRole("button", "Restore inherited", { exact: true })).toBeVisible();
    await botDrawer.getByRole("button", "Restore inherited", { exact: true }).tap();
    const restoreConfirm = screen.getByRole("dialog", `Restore inherited ${serverName}`);
    await restoreConfirm.getByRole("button", "Restore inherited", { exact: true }).tap();
    await expect(botDrawer).toHaveCount(0);

    // Delete the shared server from global Integrations.
    await app.open("/integrations?section=mcp");
    await screen.getByRole("button", `Inspect ${serverName}`, { exact: true }).tap();
    const globalDrawer = screen.getByRole("dialog", serverName);
    await globalDrawer.getByRole("button", "Delete server", { exact: true }).tap();
    const deleteConfirm = screen.getByRole("dialog", `Delete ${serverName}`);
    await deleteConfirm.getByRole("button", "Delete server", { exact: true }).tap();
    await expect(screen.getByText(serverName, { exact: true })).toHaveCount(0);
  } finally {
    await fetch(`${dex}/api/integrations/mcp/${serverName}`, { method: "DELETE" });
    await fetch(`${dex}/api/bots/${botId}`, { method: "DELETE" });
  }
});

test("creates, previews, edits, and deletes a shared skill in the Integrations workbench", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=skills");
  const dex = new URL(await browser.url()).origin;
  const skillName = `workbench-skill-${Date.now() % 100000}`;

  try {
    await screen.getByRole("button", "New skill", { exact: true }).tap();
    const createDialog = screen.getByRole("dialog", "New shared skill");
    await createDialog.getByLabel("Skill name", { exact: true }).fill(skillName);
    await createDialog.getByLabel("Description", { exact: true }).fill("Verify release checklist steps.");
    await createDialog
      .getByLabel("Instructions (Markdown)", { exact: true })
      .fill("# Checklist\n\nRun full checks before tagging.");
    await createDialog.getByRole("button", "Create skill", { exact: true }).tap();

    // Detail drawer opens automatically with rendered SKILL.md preview.
    const drawer = screen.getByRole("dialog", skillName);
    await expect(drawer.getByText("Run full checks before tagging.", { exact: true })).toBeVisible();

    // Toggle Source view and edit SKILL.md.
    await drawer.getByRole("button", "Source", { exact: true }).tap();
    await expect(drawer.getByText(/description:/)).toBeVisible();
    await drawer.getByRole("button", "Edit SKILL.md", { exact: true }).tap();
    await drawer
      .getByLabel("SKILL.md", { exact: true })
      .fill(
        `---\nname: ${skillName}\ndescription: Updated checklist\n---\n\n# Updated\n\nAll checks verified.\n`,
      );
    await drawer.getByRole("button", "Save SKILL.md", { exact: true }).tap();
    await drawer.getByRole("button", "Preview", { exact: true }).tap();
    await expect(drawer.getByText("All checks verified.", { exact: true })).toBeVisible();

    // Delete with confirmation.
    await drawer.getByRole("button", "Delete skill", { exact: true }).tap();
    const confirmDialog = screen.getByRole("dialog", `Delete ${skillName}`);
    await confirmDialog.getByRole("button", "Delete skill", { exact: true }).tap();
    await expect(screen.getByText(skillName, { exact: true })).toHaveCount(0);
  } finally {
    await fetch(`${dex}/api/integrations/skills/${skillName}`, { method: "DELETE" });
  }
});
