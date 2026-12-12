import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  deleteArtifact,
  listArtifacts,
  patchSessionSettings,
  sendMessage,
} from "../src/api/generated/sdk.gen";

test("shows session artifacts in a popover and previews versions on the Artifacts page", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `report-${Date.now()}.md`;
  const renamedFile = `renamed-${fileName}`;

  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: session } = await createBotSession({
    client,
    path: { botId: "default" },
    throwOnError: true,
  });

  const path = { botId: "default", sessionId: session.id };
  await app.open(`/b/default/s/${session.id}`);

  await mkdir(workspaceDir, { recursive: true });
  await writeFile(join(workspaceDir, fileName), "# Report v1\n\nInitial draft.\n");

  let artifactId = "";

  try {
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `artifact_publish ${JSON.stringify({ path: fileName })}` },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: "default" }, throwOnError: true });
        artifactId = data.artifacts.find((item) => item.name === fileName)?.id ?? "";

        return artifactId !== "";
      })
      .toBe(true);

    // Clicking Artifacts opens the session popover listing this session's published artifact.
    await screen.getByRole("button", "Artifacts", { exact: true }).click();
    await expect(screen.getByText("Session artifacts")).toBeVisible();
    await expect(screen.getByRole("link", "All artifacts", { exact: true })).toBeVisible();
    await browser
      .locator('[data-slot="popover-content"]')
      .getByRole("link", new RegExp(`^${fileName}`))
      .click();

    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*artifact=${artifactId}`));
    await expect(screen.getByText("Initial draft.")).toBeVisible();

    // A legacy bookmark reaches the same selected artifact and preserves its session hint.
    await app.open(`/b/default/artifacts?artifact=${artifactId}&session=${session.id}`);
    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*session=${session.id}`));
    await expect(screen.getByText("Initial draft.")).toBeVisible();
    await screen.getByRole("searchbox", "Search artifacts").fill("nomatchingartifact");
    await expect(screen.getByText("No matching artifacts")).toBeVisible();
    const reset = screen.getByRole("button", "Reset filters", { exact: true });

    await expect(reset).toHaveText("");
    await reset.click();

    // Publishing version 2 updates the preview and exposes the version selector.
    await writeFile(join(workspaceDir, fileName), "# Report v2\n\nUpdated summary.\n");
    await sendMessage({
      client,
      path,
      body: {
        id: crypto.randomUUID(),
        text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
      },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: "default" }, throwOnError: true });

        return data.artifacts.find((item) => item.id === artifactId)?.version;
      })
      .toBe(2);

    const downloadHref = () =>
      browser.evaluate(() =>
        [...document.querySelectorAll("a")]
          .find(
            (a) =>
              a.getAttribute("aria-label") === "Download" &&
              !a.closest("[inert]") &&
              a.closest('[aria-label="Artifact detail"]'),
          )
          ?.getAttribute("href"),
      );

    await expect.poll(downloadHref).toBe(`/api/artifacts/${artifactId}/versions/2`);
    await expect(screen.getByText("Updated summary.")).toBeVisible();

    // Switching back to v1 updates both Download href and preview content.
    await screen.getByRole("button", "Version 2 of 2", { exact: true }).click();
    await screen.getByRole("button", "Version 1", { exact: true }).click();
    await expect.poll(downloadHref).toBe(`/api/artifacts/${artifactId}/versions/1`);
    await expect(screen.getByText("Initial draft.")).toBeVisible();

    // Renaming updates the title without losing the selected version.
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();
    const rename = screen.getByRole("dialog", "Rename artifact");
    await rename.getByRole("textbox", "Name").fill(renamedFile);
    await rename.getByRole("button", "Save").click();
    await expect(rename).toBeHidden();
    await expect(screen.getByRole("heading", renamedFile)).toBeVisible();

    // A second Bot contributes a new Version. The older Session hint selects
    // the latest Version from that Session, not the latest global Version.
    const { data: other } = await createBot({
      client,
      body: { name: "Artifacts Lab", provider: "faux", modelId: "tool" },
      throwOnError: true,
    });

    const { data: otherSession } = await createBotSession({
      client,
      path: { botId: other.id },
      throwOnError: true,
    });

    const otherDir = join(dataDir, "agents", other.id, "workspace");

    await mkdir(otherDir, { recursive: true });
    await writeFile(join(otherDir, fileName), "# Report v3\n\nCross-bot draft.\n");

    try {
      await sendMessage({
        client,
        path: { botId: other.id, sessionId: otherSession.id },
        body: {
          id: crypto.randomUUID(),
          text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
        },
        throwOnError: true,
      });
      await expect
        .poll(async () => {
          const { data } = await listArtifacts({ client, query: {}, throwOnError: true });

          return data.artifacts.find((item) => item.id === artifactId)?.version;
        })
        .toBe(3);
      await app.open(`/artifacts?artifact=${artifactId}&session=${session.id}`);
      await expect(screen.getByText("Updated summary.")).toBeVisible();
      await screen.getByRole("button", "More actions", { exact: true }).click();
      await screen.getByRole("menuitem", "Continue editing").click();
      await expect(browser).toHaveURL(`/b/default/s/${session.id}`);
      await expect(browser.locator("textarea").first()).toHaveValue(new RegExp(`version 2\\)`));
      await screen
        .getByRole("navigation", "Workspace")
        .getByRole("link", "Artifacts", { exact: true })
        .click();
      await expect(browser).toHaveURL("/artifacts");
      await expect(screen.getByText("Cross-bot draft.")).toBeVisible();
      await screen.getByRole("combobox", "Filter by type").selectOption({ value: "HTML" });
      await expect(screen.getByText("No matching artifacts")).toBeVisible();
      await screen.getByRole("button", "Reset filters", { exact: true }).click();
      await expect(screen.getByRole("combobox", "Filter by type")).toHaveValue("All");
      await screen.getByRole("combobox", "Filter by bot").selectOption({ label: "Artifacts Lab (1)" });
      await expect(screen.getByRole("combobox", "Filter by bot")).toHaveValue(other.id);
      await expect(screen.getByText("Cross-bot draft.")).toBeVisible();
      await screen.getByRole("button", "Hide artifact list").click();
      await expect(screen.getByRole("searchbox", "Search artifacts")).toBeHidden();
      await screen.getByRole("button", "Show artifact list").click();
      await expect(screen.getByRole("searchbox", "Search artifacts")).toBeVisible();
    } finally {
      await rm(join(otherDir, fileName), { force: true });
    }

    await app.open(`/artifacts?artifact=${artifactId}`);

    // Mobile viewport drills down from list to detail and back. Primary controls are touch-sized.
    await browser.setViewport({ width: 390, height: 844 });

    const touchSizes = (...labels: string[]) =>
      browser.evaluate((names: string[]) => {
        const controls = [...document.querySelectorAll("[aria-label]")];

        return names.map((name) => {
          const bounds = controls
            .find((control) => control.getAttribute("aria-label") === name)
            ?.getBoundingClientRect();

          return bounds ? Math.min(bounds.width, bounds.height) : 0;
        });
      }, labels);

    await expect
      .poll(async () =>
        (await touchSizes("All artifacts", "Version 3 of 3", "Download", "More actions")).every(
          (size) => size >= 44,
        ),
      )
      .toBe(true);
    await screen.getByRole("button", "All artifacts", { exact: true }).click();
    await expect
      .poll(async () =>
        (await touchSizes("Filter by bot", "Filter by type", "Search artifacts")).every((size) => size >= 44),
      )
      .toBe(true);
    await expect(screen.getByRole("button", new RegExp(renamedFile))).toBeVisible();
    await screen.getByRole("button", new RegExp(renamedFile)).click();
    await expect(screen.getByRole("heading", renamedFile)).toBeVisible();

    // Deleting removes the artifact and shows the empty state.
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Delete").click();
    const confirm = screen.getByRole("dialog", "Delete artifact?");
    await confirm.getByRole("button", "Delete artifact").click();
    await expect(confirm).toBeHidden();
    await expect(screen.getByText("No artifacts yet")).toBeVisible();
    artifactId = "";
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});

for (const action of ["Delete", "Rename"] as const) {
  test(`${action} keeps the confirmed artifact when a new publication reorders the global list`, async ({
    app,
    browser,
    screen,
  }) => {
    const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
    const workspaceDir = join(dataDir, "agents", "default", "workspace");
    const prefix = `artifact-target-${crypto.randomUUID().slice(0, 8)}`;
    const first = `${prefix}-first.md`;
    const newer = `${prefix}-newer.md`;
    const renamed = `${prefix}-renamed.md`;
    const ids: string[] = [];

    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/artifacts");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: session } = await createBotSession({
      client,
      path: { botId: "default" },
      throwOnError: true,
    });

    const path = { botId: "default", sessionId: session.id };

    const list = async () => {
      const { data } = await listArtifacts({ client, query: {}, throwOnError: true });

      return data.artifacts;
    };

    async function publish(name: string) {
      await writeFile(join(workspaceDir, name), `Contents of ${name}\n`);
      await sendMessage({
        client,
        path,
        body: { id: crypto.randomUUID(), text: `artifact_publish ${JSON.stringify({ path: name })}` },
        throwOnError: true,
      });
      let id = "";
      await expect
        .poll(async () => {
          id = (await list()).find((item) => item.name === name)?.id ?? "";

          return Boolean(id);
        })
        .toBe(true);
      ids.push(id);

      return id;
    }

    await mkdir(workspaceDir, { recursive: true });

    try {
      await patchSessionSettings({
        client,
        path,
        body: { provider: "faux", modelId: "tool" },
        throwOnError: true,
      });
      const firstId = await publish(first);
      await screen.getByRole("searchbox", "Search artifacts").fill(prefix);
      await expect(screen.getByRole("heading", first, { exact: true })).toBeVisible();
      await expect(browser).toHaveURL("/artifacts");
      await screen.getByRole("button", "More actions", { exact: true }).click();
      await screen.getByRole("menuitem", action, { exact: true }).click();
      const dialog = screen.getByRole("dialog", action === "Delete" ? "Delete artifact?" : "Rename artifact");
      await expect(dialog).toBeVisible();

      // The dialog stays open while the live list makes the newer artifact the implicit selection.
      const newerId = await publish(newer);
      await expect
        .poll(() => browser.evaluate(() => document.getElementById("page-title")?.textContent))
        .toBe(newer);

      if (action === "Delete") {
        await expect(
          dialog.getByText(`Delete “${first}” with all its versions? This action cannot be undone.`),
        ).toBeVisible();
        await dialog.getByRole("button", "Delete artifact", { exact: true }).click();
      } else {
        await expect(
          dialog.getByText(`Change the name of “${first}”. Earlier links still open the same file.`),
        ).toBeVisible();
        await dialog.getByRole("textbox", "Name", { exact: true }).fill(renamed);
        await dialog.getByRole("button", "Save", { exact: true }).click();
      }

      await expect(dialog).toBeHidden();
      const files = await list();
      expect(files.find((item) => item.id === firstId)?.name).toBe(action === "Delete" ? undefined : renamed);
      expect(files.find((item) => item.id === newerId)?.name).toBe(newer);
    } finally {
      await Promise.all([
        ...ids.map((artifactId) => deleteArtifact({ client, path: { artifactId } })),
        rm(join(workspaceDir, first), { force: true }),
        rm(join(workspaceDir, newer), { force: true }),
      ]);
    }
  });
}

test("offers Save instead of requesting SVG bytes in a Local Native workspace", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(dataDir, "agents", "default", "workspace");
  const fileName = `artifact-${crypto.randomUUID()}.svg`;
  const localOrigin = "https://local.dex.internal";

  await app.open("/artifacts");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: session } = await createBotSession({
    client,
    path: { botId: "default" },
    throwOnError: true,
  });

  const path = { botId: "default", sessionId: session.id };
  let artifactId = "";

  try {
    await mkdir(workspace, { recursive: true });
    await writeFile(
      join(workspace, fileName),
      '<svg xmlns="http://www.w3.org/2000/svg" width="20" height="12"><rect width="20" height="12"/></svg>',
    );
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `artifact_publish ${JSON.stringify({ path: fileName })}` },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: {}, throwOnError: true });

        artifactId = data.artifacts.find((item) => item.name === fileName)?.id ?? "";

        return Boolean(artifactId);
      })
      .toBe(true);
    const href = `/artifacts?artifact=${artifactId}`;
    const bytes = `/api/artifacts/${artifactId}/versions/1`;
    const image = screen.getByRole("img", fileName, { exact: true });

    const imageWidth = () =>
      browser.evaluate(
        (target) => [...document.images].find((entry) => entry.alt === target)?.naturalWidth,
        fileName,
      );

    await browser.setViewport({ width: 1440, height: 900 });
    await app.open(href);
    await expect(image).toBeVisible();
    await expect.poll(imageWidth).toBe(20);
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexEmbedded/1 DexPlatform/macOS",
      });
    });
    await browser.reload();
    await expect(image).toBeVisible();
    await expect.poll(imageWidth).toBe(20);

    // Forward real server responses through the canonical Apple Local origin so the
    // workspace check uses Chromium's location instead of a patched application value.
    const localRequests: string[] = [];

    await browser.route(`${localOrigin}/**`, async (route) => {
      const { pathname, search } = new URL(route.request.url);

      localRequests.push(pathname);

      if (pathname === "/api/events/stream") {
        await route.fulfill({ status: 204 });

        return;
      }

      const response = await fetch(`${origin}${pathname}${search}`);
      const contentType = response.headers.get("content-type") ?? undefined;

      await route.fulfill({
        status: response.status,
        contentType,
        body: new Uint8Array(await response.arrayBuffer()),
      });
    });
    await app.open(`${localOrigin}${href}`);
    const detail = screen.getByRole("region", "Artifact detail");

    await expect(detail.getByText("Save this SVG, then open the saved file to view it.")).toBeVisible();
    await expect(image).toHaveCount(0);
    await expect(detail.getByRole("link", "Download", { exact: true })).toHaveAttribute("href", bytes);
    expect(localRequests).toContain(`/api/artifacts/${artifactId}/versions`);
    expect(localRequests).not.toContain(bytes);
  } finally {
    await browser.unroute(`${localOrigin}/**`);

    if (artifactId) await deleteArtifact({ client, path: { artifactId } }).catch(() => {});
    await rm(join(workspace, fileName), { force: true });
  }
});
