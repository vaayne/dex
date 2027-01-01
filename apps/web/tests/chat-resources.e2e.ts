import { mkdir, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createProject,
  createTaskEntry,
  getMainSession,
  listTasks,
  sendMessage,
  setSessionSettings,
} from "../src/api/generated/sdk.gen";
import { publishArtifact, waitForArtifactTurn } from "./fixtures/artifact";

type Client = ReturnType<typeof createClient>;

async function projectChat(client: Client, name: string) {
  const { data: project } = await createProject({ client, body: { name }, throwOnError: true });
  const path = { botId: "coordinator", sessionId: project.mainSessionId };
  await setSessionSettings({ client, path, body: { provider: "faux", modelId: "tool" }, throwOnError: true });

  return { project, path, chat: "/b/coordinator/s/" + path.sessionId };
}

async function publish(client: Client, path: { botId: string; sessionId: number }, ext: string) {
  const workspace = join(
    process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data"),
    "agents",
    path.botId,
    "workspace",
  );

  const file = crypto.randomUUID() + "." + ext;
  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, file), "Review notes");

  try {
    return await publishArtifact(client, path, file);
  } finally {
    await rm(join(workspace, file), { force: true });
  }
}

test("Chat version cards keep the Project, Version and Session across reload and Back", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const { project, path, chat } = await projectChat(client, "Cedar");
  const file = await publish(client, path, "md");
  const html = await publish(client, path, "html");
  await app.open(chat);
  const card = screen.getByRole("region", "Artifact: " + file.name, { exact: true });
  const filter = screen.getByLabel("Filter by project");

  async function checkLink(id: string) {
    await expect(filter).toHaveValue(project.id);
    const params = new URL(await browser.url()).searchParams;
    expect(params.get("artifact")).toBe(id);
    expect(params.get("version")).toBe("1");
    expect(params.get("session")).toBe(String(path.sessionId));
    await screen.getByRole("button", "Back to previous page").click();
    await expect(browser).toHaveURL(chat);
  }

  await card.getByRole("link", file.name, { exact: true }).click();
  await expect(filter).toHaveValue(project.id);
  await browser.reload();
  await checkLink(file.id);
  await card.getByRole("link", "Open", { exact: true }).click();
  await checkLink(file.id);
  await screen
    .getByRole("region", "Artifact: " + html.name, { exact: true })
    .getByRole("button", "Artifact actions")
    .click();
  await screen.getByRole("menuitem", "Open in Artifacts").click();
  await checkLink(html.id);

  const { data: bot } = await createBot({
    client,
    body: { name: "Oak", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const plain = await publish(client, { botId: bot.id, sessionId: main.id }, "md");
  await app.open("/b/" + bot.id);
  await screen
    .getByRole("region", "Artifact: " + plain.name)
    .getByRole("link", "Open", { exact: true })
    .click();
  await expect(filter).toHaveValue("");
  expect(new URL(await browser.url()).searchParams.has("project")).toBe(false);
});

test("Task cards keep explicit deliverables across Projects and Task wake opens the delivery Project Board", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const other = await projectChat(client, "Other");
  const file = await publish(client, other.path, "md");
  const { project, path, chat } = await projectChat(client, "Birch");

  const { data: bot } = await createBot({
    client,
    body: { name: "Delivery", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const title = "Review " + crypto.randomUUID();
  await sendMessage({
    client,
    path,
    body: {
      id: crypto.randomUUID(),
      text: "task_new " + JSON.stringify({ title, status: "in_progress", assigneeBotId: bot.id }),
    },
    throwOnError: true,
  });
  await waitForArtifactTurn(client, path);
  const { data } = await listTasks({ client, query: { projectId: project.id }, throwOnError: true });
  const task = data.tasks.find((t) => t.title === title)!;
  await createTaskEntry({
    client,
    path: { taskKey: task.key },
    body: { content: "Review " + file.url },
    headers: { "If-Match": task.revision },
    throwOnError: true,
  });
  await app.open(chat);
  await screen.getByRole("button", "Expand " + task.key + " details", { exact: true }).click();
  await screen
    .getByRole("list", "Timeline for " + task.key)
    .getByRole("link", "v1", { exact: true })
    .click();
  const filter = screen.getByLabel("Filter by project");
  await expect(filter).toHaveValue(project.id);
  await browser.reload();
  await expect(filter).toHaveValue(project.id);
  await expect(
    screen.getByRole("region", "Artifact detail").getByRole("link", "Download", { exact: true }),
  ).toHaveAttribute("href", file.url);
  await screen.getByRole("button", "Back to previous page").click();
  await expect(browser).toHaveURL(chat);
  const delivery = "/b/" + bot.id + "/s/" + task.responsibleSessionId;
  await app.open(delivery);
  await screen.getByRole("link", "Task wake", { exact: true }).first().click();
  await expect(filter).toHaveValue(project.id);
  await browser.reload();
  await expect(filter).toHaveValue(project.id);
  await screen.getByRole("button", "Back to previous page").click();
  await expect(browser).toHaveURL(delivery);
});
