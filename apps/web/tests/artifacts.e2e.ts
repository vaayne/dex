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
} from "../src/api/generated/sdk.gen";
import { publishArtifact } from "./fixtures/artifact";

test("shows session artifacts in a popover and previews versions on the Artifacts page", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `report-${Date.now()}.md`;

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
    artifactId = (await publishArtifact(client, path, fileName)).id;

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
    await screen.getByRole("button", "Reset filters", { exact: true }).click();

    // Publishing version 2 updates the preview and exposes the version selector.
    await writeFile(join(workspaceDir, fileName), "# Report v2\n\nUpdated summary.\n");
    await publishArtifact(client, path, fileName, { id: artifactId, version: 2 });

    const detail = screen.getByRole("region", "Artifact detail");
    const download = detail.getByRole("link", "Download", { exact: true });

    await expect(download).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/2`);
    await expect(screen.getByText("Updated summary.")).toBeVisible();

    // Switching back to v1 updates both Download href and preview content.
    await screen.getByRole("button", "Version 2 of 2", { exact: true }).click();
    await screen.getByRole("button", "Version 1", { exact: true }).click();
    await expect(download).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/1`);
    await expect(screen.getByText("Initial draft.")).toBeVisible();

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
      await publishArtifact(client, { botId: other.id, sessionId: otherSession.id }, fileName, {
        id: artifactId,
        version: 3,
      });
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
      await screen.getByRole("button", "Hide artifact list").click();
      await expect(screen.getByRole("searchbox", "Search artifacts")).toBeHidden();
      await screen.getByRole("button", "Show artifact list").click();
      await expect(screen.getByRole("searchbox", "Search artifacts")).toBeVisible();
    } finally {
      await rm(join(otherDir, fileName), { force: true });
    }

    await app.open(`/artifacts?artifact=${artifactId}`);

    // A mobile detail drills back to the list and can be reopened.
    await browser.setViewport({ width: 390, height: 844 });

    await screen.getByRole("button", "All artifacts", { exact: true }).click();
    await expect(screen.getByRole("button", new RegExp(fileName))).toBeVisible();
    await screen.getByRole("button", new RegExp(fileName)).click();
    await expect(screen.getByRole("heading", fileName)).toBeVisible();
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
      const { id } = await publishArtifact(client, path, name);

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
