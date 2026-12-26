import { test } from "@e2e-dev/web";
import { expect } from "e2e";

type CapturedMail = { from: string; to: string[]; data: string };

type MailService = {
  host: string;
  imapPort: number;
  smtpPort: number;
  received: () => Promise<CapturedMail[]>;
};

test("authorizes email tools, shows the frozen message, and sends after Owner approval", async ({
  app,
  browser,
  screen,
  services,
}) => {
  // SAFETY: e2e.config.ts always starts the typed mail fixture for the web target.
  const mail = (services as { mail: MailService }).mail;
  const suffix = Date.now().toString(36);
  const botName = `Mailer ${suffix}`;
  const accountName = `Inbox ${suffix}`;
  const username = `work-${suffix}`;
  const from = `${username}@example.test`;
  const subject = `Approval ${suffix}`;
  const body = "First line\n\nSecond line";

  await app.open("/integrations?section=plugins");
  const origin = new URL(await browser.url()).origin;

  // Install the built-in email plugin with the default shared read scope.
  await screen.getByRole("button", "Add Plugin", { exact: true }).tap();
  const addPlugin = screen.getByRole("dialog", "Add Plugin");
  await addPlugin.getByLabel("Built-in plugin", { exact: true }).selectOption({ value: "email" });
  await expect(addPlugin.getByRole("button", "View builtin/email/plugin.json")).toBeVisible();
  const readScope = "This grants read access only. Each Bot can use only its own email subscriptions.";
  await expect(addPlugin.getByText(readScope, { exact: false })).toBeVisible();
  await addPlugin.getByRole("button", "Install email", { exact: true }).tap();
  await expect(addPlugin).toHaveCount(0);
  const enable = screen.getByRole("switch", "Enable email", { exact: true });
  await expect(enable).not.toBeChecked();
  await enable.tap();
  await expect(enable).toBeChecked();

  await screen.getByRole("link", "Open email", { exact: true }).tap();
  await screen.getByText("Plugin settings", { exact: true }).tap();
  await expect(
    screen.getByText("Each subscription has its own credentials. Grant send and reply separately.", {
      exact: true,
    }),
  ).toBeVisible();
  await screen.getByRole("button", "Change tool access", { exact: true }).tap();
  await expect(screen.getByText(readScope, { exact: false })).toBeVisible();

  const created = await fetch(`${origin}/api/bots`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({
      name: botName,
      provider: "faux",
      modelId: "tool",
      thinkingLevel: "off",
    }),
  });

  expect(created.status).toBe(201);
  const bot: { id: string; name: string } = await created.json();

  // Add one mailbox subscription, set its credential through the Event page, then enable it.
  await app.open("/integrations?section=events");
  await screen.getByLabel("Search events", { exact: true }).fill("Email");
  await screen.getByRole("button", "Add email", { exact: true }).tap();
  const eventDialog = screen.getByRole("dialog", "Add email");
  await eventDialog.getByLabel("Event name", { exact: true }).fill(accountName);
  await eventDialog.getByLabel("Bot", { exact: true }).selectOption({ value: bot.id });
  await eventDialog.getByLabel("From", { exact: true }).fill(from);
  await eventDialog.getByLabel("Imap Host", { exact: true }).fill(mail.host);
  await eventDialog.getByLabel("Imap Port", { exact: true }).fill(String(mail.imapPort));
  await eventDialog.getByLabel("Imap Security", { exact: true }).selectOption({ label: "tls" });
  await eventDialog.getByLabel("Smtp Host", { exact: true }).fill(mail.host);
  await eventDialog.getByLabel("Smtp Port", { exact: true }).fill(String(mail.smtpPort));
  await eventDialog.getByLabel("Smtp Security", { exact: true }).selectOption({ label: "tls" });
  await eventDialog.getByLabel("Username", { exact: true }).fill(username);
  await eventDialog.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await eventDialog.getByRole("button", "Save Event", { exact: true }).tap();
  await expect(eventDialog).toHaveCount(0);

  await screen.getByRole("link", `View Event for ${accountName}`, { exact: true }).tap();
  await expect(browser).toHaveURL(/\/integrations\/events\/[0-9a-f-]+$/);
  const subscriptionId = new URL(await browser.url()).pathname.split("/").at(-1);

  if (!subscriptionId) throw new Error("Missing subscription ID");

  await screen.getByRole("button", "Set password", { exact: true }).tap();
  const secretDialog = screen.getByRole("dialog", "Set password");
  await secretDialog.getByLabel("Secret value", { exact: true }).fill("synthetic-mail-password");
  await secretDialog.getByRole("button", "Save secret", { exact: true }).tap();
  await expect(secretDialog).toHaveCount(0);
  await expect(screen.getByRole("button", "Set password · Saved", { exact: true })).toBeVisible();

  await screen.getByRole("button", "Edit Event", { exact: true }).tap();
  const editDialog = screen.getByRole("dialog", "Edit Event");
  await editDialog.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await editDialog.getByRole("button", "Save Event", { exact: true }).tap();
  await expect(editDialog).toHaveCount(0);

  // The configured account reaches the isolated IMAP capture server through Dex.
  await screen.getByRole("button", "Preview poll", { exact: true }).tap();
  const previewDialog = screen.getByRole("dialog", "Preview poll");
  await previewDialog.getByRole("button", "Read preview", { exact: true }).tap();
  await expect(previewDialog.getByText("The poll returned no events.", { exact: true })).toBeVisible();
  await previewDialog.getByRole("button", "Cancel", { exact: true }).tap();

  // Read tools are shared; write tools stay off until granted individually in the Web UI.
  await app.open(`/b/${bot.id}/integrations?section=plugins`);
  const useSend = screen.getByRole("switch", "Use email_send", { exact: true });
  const useReply = screen.getByRole("switch", "Use email_reply", { exact: true });
  await useSend.waitFor();
  await expect(screen.getByRole("switch", "Use email_accounts", { exact: true })).toBeChecked();
  await expect(screen.getByRole("switch", "Use email_search", { exact: true })).toBeChecked();
  await expect(screen.getByRole("switch", "Use email_read", { exact: true })).toBeChecked();
  await expect(useSend).not.toBeChecked();
  await expect(useReply).not.toBeChecked();
  await expect(screen.getByText("Shared email Tools credentials", { exact: false })).toHaveCount(0);
  await expect(
    screen.getByText(
      "Reads local data from this Bot’s email subscriptions without a network connection or credentials.",
      { exact: true },
    ),
  ).toHaveCount(3);
  await expect(
    screen.getByText(
      "Each message requires Owner approval. Dex uses the SMTP server and credentials of this Bot’s selected subscription (smtpPassword or, if unset, password).",
      { exact: true },
    ),
  ).toHaveCount(2);
  await useSend.tap();
  await expect(useSend).toBeChecked();
  await expect(useReply).not.toBeChecked();
  await expect
    .poll(async () => {
      const response = await fetch(`${origin}/api/bots/${bot.id}/integrations`);

      return (await response.json()).reloadPending;
    })
    .toBe(false);

  // The Bot asks the Owner to approve the frozen message in the Web Session.
  const sessionResponse = await fetch(`${origin}/api/bots/${bot.id}/sessions`, { method: "POST" });
  expect(sessionResponse.status).toBe(201);
  const session: { id: number } = await sessionResponse.json();
  await app.open(`/b/${bot.id}/s/${session.id}`);
  const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
  await composer.waitFor();
  await composer.fill(
    `email_send ${JSON.stringify({
      account: subscriptionId,
      to: ["one@example.test", "two@example.test"],
      subject,
      body,
    })}`,
  );
  await screen.getByRole("button", "Send message", { exact: true }).tap();

  const card = screen.getByRole("region", "Question from the bot", { exact: true });
  await card.waitFor();

  const frozen = await browser.evaluate(
    () => document.querySelector('[aria-label="Question from the bot"] p')?.textContent ?? "",
  );

  expect(frozen).toContain("Approval expires in 10 minutes.");
  expect(frozen).toContain(`Account: ${subscriptionId}`);
  expect(frozen).toContain(`From: ${from}`);
  expect(frozen).toContain("To: one@example.test, two@example.test");
  expect(frozen).toContain(`Subject: ${subject}`);
  expect(frozen).toContain("First line\n\nSecond line");
  expect(await mail.received()).toHaveLength(0);

  // Only the Owner's explicit confirmation submits the message to the isolated capture server.
  await screen.getByRole("button", /Send this email/).tap();
  await expect(card).toHaveCount(0);
  await expect.poll(async () => (await mail.received()).length).toBe(1);
  const sent = (await mail.received())[0];

  if (!sent) throw new Error("No captured message");
  expect(sent.from).toBe(from);
  expect(sent.to).toEqual(["one@example.test", "two@example.test"]);
  expect(sent.data).toContain(`Subject: ${subject}`);
  expect(sent.data).toContain("First line\r\n\r\nSecond line");

  await app.open(`/integrations/events/${subscriptionId}`);
  await screen.getByRole("button", "Delete Event", { exact: true }).tap();
  await screen.getByText(/deletes the credentials and saved email/).waitFor();

  const cleanup = await fetch(`${origin}/api/settings/events/${subscriptionId}`, { method: "DELETE" });
  expect(cleanup.status).toBe(204);
});
