import { useEffect, useId, useRef, useState, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { ChevronDown, ChevronRight, Plus } from "lucide-react";
import {
  getBotIntegrationsQueryKey,
  getHealthOptions,
  getSharedIntegrationsOptions,
  getSharedIntegrationsQueryKey,
  listBotsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import {
  createBotSession,
  getBotIntegrations,
  getSharedIntegrations,
  sendMessage,
} from "../api/generated/sdk.gen";
import type { McpServerInput, SharedIntegrations, SkillCatalogEntry } from "../api/generated/types.gen";
import { AdaptiveOverlay } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Field, Input, RadioSegments, Select } from "../components/form";
import { MarkdownBody } from "../components/markdown-body";
import { FramedPage, Note } from "../components/page";
import { Button } from "../components/ui/button";
import { Switch } from "../components/ui/switch";
import {
  checkMcpHeaders,
  mcpServerName,
  requiresVault,
  saveMcpDeclaration,
  type McpDraft,
  type McpHeaderDraft,
} from "../lib/mcp-declaration";
import { errorText, refreshSessions } from "../lib/queries";
import {
  buildSkillInstallPrompt,
  skillRawMarkdownUrl,
  skillSource,
  stripSkillFrontmatter,
} from "../lib/skill-install";
import { newId } from "../lib/utils";
import { GoogleMcpClientFields, reusedClientSecret, type GoogleClientForm } from "./google-mcp-client";
import { McpWorkbench } from "../components/integrations/mcp-workbench";
import { EventsWorkbench } from "../components/integrations/events-workbench";
import { ToolServices } from "../components/integrations/tool-services";
import { PluginsWorkbench } from "../components/integrations/plugins-workbench";
import { SecretsWorkbench } from "../components/integrations/secrets-workbench";
import { SkillsWorkbench } from "../components/integrations/skills-workbench";
import { IntegrationTabs, type IntegrationSection } from "../components/integration-tabs";
import { Configuration, McpServerStatus, useAuthorizeMcp } from "./skills";

const vaultName = /^[A-Za-z_][A-Za-z0-9_]*$/;

type AddIntegration = "mcp" | "skill";

export type IntegrationsSearch = {
  section?: IntegrationSection;
  add?: AddIntegration;
  target?: string;
  plugin?: string;
};

export function IntegrationsPage({
  plugin,
  section,
  add,
  target,
  onSectionChange,
  onAdd,
  onClose,
}: IntegrationsSearch & {
  onSectionChange: (section: IntegrationSection) => void;
  onAdd: () => void;
  onClose: () => void;
}) {
  const health = useQuery(getHealthOptions());
  const accounts = health.data?.manageUsers !== undefined;

  const mode =
    add === "skill" ? "skills" : add === "mcp" ? "mcp" : (section ?? (accounts ? "mcp" : "plugins"));

  const restricted = accounts && (mode === "plugins" || mode === "secrets");

  const [adding, setAdding] = useState(false);
  const addLabel = mode === "events" ? "Add Event" : mode === "mcp" ? "Add MCP server" : "Add Tool";

  const query = useQuery({
    ...getSharedIntegrationsOptions(),
    staleTime: 0,
    enabled: mode === "tools" || mode === "mcp" || mode === "skills",
    refetchOnMount: "always",
  });

  const [install, setInstall] = useState<SkillCatalogEntry>();
  const [draft, setDraft] = useState<McpDraft>();
  const [createSkillOpen, setCreateSkillOpen] = useState(false);
  const [createSecretOpen, setCreateSecretOpen] = useState(false);

  const mcpHeading = useRef<HTMLHeadingElement>(null);
  const skillsHeading = useRef<HTMLHeadingElement>(null);
  const eventsHeading = useRef<HTMLHeadingElement>(null);
  const pluginsHeading = useRef<HTMLHeadingElement>(null);
  const secretsHeading = useRef<HTMLHeadingElement>(null);
  const previousAdd = useRef(add);
  const mcpTrigger = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    const closedMcp = previousAdd.current === "mcp" && !add;
    previousAdd.current = add;

    if (closedMcp && mcpTrigger.current) {
      mcpTrigger.current = null;

      return;
    }

    if (add) return;

    const targetHeading =
      mode === "skills"
        ? skillsHeading
        : mode === "events"
          ? eventsHeading
          : mode === "plugins"
            ? pluginsHeading
            : mode === "secrets"
              ? secretsHeading
              : mcpHeading;

    const frame = requestAnimationFrame(() => targetHeading.current?.focus());

    return () => cancelAnimationFrame(frame);
  }, [add, mode]);

  function openMcp(trigger: HTMLButtonElement, prefill?: McpDraft) {
    mcpTrigger.current = trigger;
    setDraft(prefill);
    onAdd();
  }

  if (!health.isSuccess) return health.isError ? <Failure error={health.error} /> : <Loading />;

  return (
    <FramedPage
      headerTitle="Integrations"
      title="Integrations"
      wide
      toolbar={
        <IntegrationTabs
          shared
          account={accounts}
          mode={mode === "tools" ? "mcp" : mode === "events" && !accounts ? "plugins" : mode}
          onSectionChange={(next) => {
            setAdding(false);
            onSectionChange(next);
          }}
        />
      }
      actions={
        restricted ? null : mode === "tools" || mode === "mcp" || mode === "events" ? (
          <Button
            variant="ghost"
            size="icon"
            aria-label={addLabel}
            className="size-11 rounded-lg sm:hidden"
            onClick={(event) => {
              if (mode === "mcp") return openMcp(event.currentTarget);
              mcpTrigger.current = event.currentTarget;
              setAdding(true);
            }}
          >
            <Plus aria-hidden />
          </Button>
        ) : mode === "skills" ? (
          <Button
            variant="ghost"
            size="icon"
            aria-label="New skill"
            className="size-11 rounded-lg sm:hidden"
            onClick={() => setCreateSkillOpen(true)}
          >
            <Plus aria-hidden />
          </Button>
        ) : mode === "plugins" ? null : (
          <Button
            variant="ghost"
            size="icon"
            aria-label="Add secret"
            className="size-11 rounded-lg sm:hidden"
            onClick={() => setCreateSecretOpen(true)}
          >
            <Plus aria-hidden />
          </Button>
        )
      }
      contentActions={
        restricted ? null : mode === "tools" || mode === "mcp" || mode === "events" ? (
          <Button
            size="sm"
            aria-label={addLabel}
            className="rounded-lg px-3"
            onClick={(event) => {
              if (mode === "mcp") return openMcp(event.currentTarget);
              mcpTrigger.current = event.currentTarget;
              setAdding(true);
            }}
          >
            <Plus aria-hidden />
            <span>{addLabel}</span>
          </Button>
        ) : mode === "skills" ? (
          <Button
            size="sm"
            aria-label="New skill"
            className="rounded-lg px-3"
            onClick={() => setCreateSkillOpen(true)}
          >
            <Plus aria-hidden />
            <span>New skill</span>
          </Button>
        ) : mode === "plugins" ? null : (
          <Button
            size="sm"
            aria-label="Add secret"
            className="rounded-lg px-3"
            onClick={() => setCreateSecretOpen(true)}
          >
            <Plus aria-hidden />
            <span>Add secret</span>
          </Button>
        )
      }
    >
      {restricted ? (
        <Note>
          Host plugins and shared host secrets are unavailable in accounts mode. Use the Vault in a Bot to
          store private credentials.
        </Note>
      ) : mode === "events" ? (
        <EventsWorkbench
          account={accounts}
          heading={eventsHeading}
          adding={adding}
          close={() => setAdding(false)}
          target={target}
        />
      ) : mode === "plugins" ? (
        <PluginsWorkbench key={plugin} initialSearch={plugin} heading={pluginsHeading} target={target} />
      ) : mode === "secrets" ? (
        <SecretsWorkbench
          scope={{ kind: "shared" }}
          heading={secretsHeading}
          createOpen={createSecretOpen}
          onCreateOpenChange={setCreateSecretOpen}
        />
      ) : (
        <>
          {query.isError ? (
            <Failure
              title="Could not load shared integrations"
              error={query.error}
              retry={() => void query.refetch()}
            />
          ) : null}
          {query.data ? <Configuration extensions={{ warnings: query.data.errors, errors: [] }} /> : null}
          {query.isPending ? <Loading /> : null}
          {mode === "tools" || mode === "mcp" ? (
            <McpWorkbench
              scope={{ kind: "shared" }}
              heading={mcpHeading}
              servers={query.data?.servers}
              onAdd={openMcp}
              renderServices={
                mode === "tools" && !accounts
                  ? (search, hasServers, clear) => (
                      <ToolServices
                        search={search}
                        hasServers={hasServers}
                        clear={clear}
                        adding={adding}
                        close={() => setAdding(false)}
                        target={target}
                        onMcp={() => {
                          setAdding(false);
                          setDraft(undefined);
                          onAdd();
                        }}
                      />
                    )
                  : undefined
              }
            />
          ) : (
            <SkillsWorkbench
              scope={{ kind: "shared" }}
              heading={skillsHeading}
              skills={query.data?.skills}
              focusSearch={add === "skill"}
              onInstallCatalog={setInstall}
              createOpen={createSkillOpen}
              onCreateOpenChange={setCreateSkillOpen}
            />
          )}
        </>
      )}
      {add === "mcp" ? (
        <AddMcpServerDialog
          key={target}
          initialTarget={target}
          draft={draft}
          onClose={onClose}
          finalFocus={mcpTrigger}
        />
      ) : null}
      {install ? (
        <InstallSkillDialog
          key={install.id}
          skill={install}
          initialTarget={target}
          onClose={() => setInstall(undefined)}
        />
      ) : null}
    </FramedPage>
  );
}

type BotTarget = { id: string; name: string };

type AddDialogProps = { initialTarget?: string; onClose: () => void };

function useTarget(initialTarget?: string) {
  const [selected, setSelected] = useState(initialTarget);
  const list = useQuery({ ...listBotsOptions(), refetchOnMount: "always" });

  const bots = (list.data?.bots ?? []).flatMap((bot) => (bot.id ? [{ id: bot.id, name: bot.name }] : []));

  const bot = bots.find((item) => item.id === selected);
  const checking = !list.isFetchedAfterMount && list.isFetching;
  const valid = selected === undefined || (!!bot && !checking && !list.isError);

  return { selected, setSelected, bots, bot, checking, valid, list };
}

function TargetField({ target, disabled }: { target: ReturnType<typeof useTarget>; disabled?: boolean }) {
  const { selected, setSelected, bots, bot, checking, list } = target;
  const unavailable = selected !== undefined && !bot;

  return (
    <>
      <Field
        label="Target"
        hint="Bots inherit a shared entry unless they override or disable it."
        error={
          unavailable && !checking && list.isSuccess
            ? "This Bot is not available. Choose a target."
            : undefined
        }
      >
        {({ id, describedBy, invalid }) => (
          <Select
            id={id}
            aria-describedby={describedBy}
            aria-invalid={invalid || undefined}
            disabled={disabled}
            value={unavailable ? "?" : (bot?.id ?? "")}
            onChange={(event) => setSelected(event.target.value || undefined)}
          >
            {unavailable ? (
              <option value="?" disabled>
                {checking ? "Checking target…" : "Unavailable Bot"}
              </option>
            ) : null}
            <option value="">Shared (all Bots)</option>
            {bots.map((item) => (
              <option key={item.id} value={item.id}>
                {item.name}
              </option>
            ))}
          </Select>
        )}
      </Field>
      {list.isError ? (
        <Failure title="Could not load Bots" error={list.error} retry={() => void list.refetch()} />
      ) : null}
    </>
  );
}

const maxSkillPreviewBytes = 256 * 1024;

function SkillMarkdownPreview({ sourceUrl }: { sourceUrl: string }) {
  const source = skillSource(sourceUrl);
  const rawUrl = skillRawMarkdownUrl(sourceUrl);

  const preview = useQuery({
    queryKey: ["skillPreview", rawUrl],
    enabled: !!rawUrl,
    staleTime: 5 * 60 * 1000,
    retry: false,
    queryFn: async ({ signal }) => {
      const response = await fetch(rawUrl!, { signal, credentials: "omit" });

      if (!response.ok) throw new Error(`HTTP ${response.status}`);

      const text = await response.text();

      return text.length > maxSkillPreviewBytes ? `${text.slice(0, maxSkillPreviewBytes)}\n\n…` : text;
    },
  });

  const body = preview.data ? stripSkillFrontmatter(preview.data) : "";

  return (
    <div className="overflow-hidden rounded-lg border border-border bg-muted/20">
      <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2">
        <span className="font-mono text-xs font-medium text-foreground">SKILL.md</span>
        {source ? (
          <a
            href={source}
            target="_blank"
            rel="noreferrer"
            className="text-xs text-muted-foreground underline hover:text-foreground"
          >
            View on GitHub
          </a>
        ) : null}
      </div>
      <div className="max-h-72 overflow-y-auto px-3.5 py-3">
        {preview.isPending ? (
          <p role="status" className="text-xs text-muted-foreground">
            Loading SKILL.md…
          </p>
        ) : preview.isError ? (
          <p className="text-xs text-muted-foreground">Could not load SKILL.md preview.</p>
        ) : body ? (
          <MarkdownBody content={body} />
        ) : (
          <p className="text-xs text-muted-foreground">SKILL.md is empty.</p>
        )}
      </div>
    </div>
  );
}

function InstallSkillDialog({
  initialTarget,
  onClose,
  skill,
}: AddDialogProps & { skill: SkillCatalogEntry }) {
  const target = useTarget(initialTarget);
  const navigate = useNavigate();

  const [attempt, setAttempt] = useState<{
    botId: string;
    sessionId: number;
    messageId: string;
    text: string;
  }>();

  const level: "dex" | "agent" = target.bot ? "agent" : "dex";
  const reviewBot = target.bot ?? target.bots.find((bot) => bot.id === "default") ?? target.bots[0];

  const install = useMutation({
    mutationFn: async (botId: string) => {
      let request = attempt;

      if (!request) {
        const text = buildSkillInstallPrompt({
          sourceUrl: skill.sourceUrl,
          directoryPath: skill.directoryPath,
          level,
        });

        const { data } = await createBotSession({ path: { botId }, throwOnError: true });

        // Retry the same session and message if Dex accepted the input but the response was lost.
        request = { botId, sessionId: data.id, messageId: newId(), text };

        setAttempt(request);
      }

      const { sessionId, messageId, text } = request;

      await sendMessage({ path: { botId, sessionId }, body: { id: messageId, text }, throwOnError: true });
      await refreshSessions(botId);

      return { botId, sessionId: String(sessionId) };
    },
  });

  const locked = install.isPending || !!attempt;
  const canStart = !!reviewBot && target.valid && !install.isPending;
  const failedSession = install.isError ? attempt : undefined;

  return (
    <AdaptiveOverlay
      title={`Install ${skill.name}`}
      description="A Bot reviews the skill in a new Session. Risky or uncertain installs require Owner approval."
      pending={install.isPending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={install.isPending} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="install-skill" disabled={!canStart}>
            {install.isPending ? "Starting…" : failedSession ? "Retry sending" : "Start install"}
          </Button>
        </>
      }
    >
      <form
        id="install-skill"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (!canStart || !reviewBot) return;

          install.mutate(reviewBot.id, {
            onSuccess: (params) => {
              void navigate({ to: "/b/$botId/s/$sessionId", params });
            },
          });
        }}
      >
        <TargetField target={target} disabled={locked} />
        <SkillMarkdownPreview sourceUrl={skill.sourceUrl} />
        {install.isError ? (
          <Failure title="Could not start the install" error={install.error}>
            {failedSession ? (
              <Link
                to="/b/$botId/s/$sessionId"
                params={{ botId: failedSession.botId, sessionId: String(failedSession.sessionId) }}
                className="underline"
              >
                Open the install Session
              </Link>
            ) : null}
          </Failure>
        ) : null}
      </form>
    </AdaptiveOverlay>
  );
}

type Auth = Exclude<McpDraft["auth"], "oauth-client">;

/** A saved declaration. savedAt tells a status read after the save from the list cached before it. */
type Added = { name: string; auth: Auth; savedAt: number; bot?: BotTarget };

const authOptions = [
  { value: "none", label: "No authentication" },
  { value: "header", label: "HTTP headers" },
  { value: "oauth", label: "Browser OAuth" },
] as const;

type HeaderRow = McpHeaderDraft & { id: string };

function AddMcpServerDialog({
  initialTarget,
  onClose,
  draft,
  finalFocus,
}: AddDialogProps & {
  draft?: McpDraft;
  finalFocus: RefObject<HTMLButtonElement | null>;
}) {
  const target = useTarget(initialTarget);
  const client = useQueryClient();
  const google = draft?.auth === "oauth-client" ? draft : undefined;
  const docsUrl = draft?.docsUrl && /^https:\/\//i.test(draft.docsUrl) ? draft.docsUrl : undefined;
  const [name, setName] = useState(draft?.name ?? "");
  const [url, setUrl] = useState(draft?.url ?? "");
  const [auth, setAuth] = useState<Auth>(draft?.auth === "oauth-client" ? "oauth" : (draft?.auth ?? "none"));

  const [googleClient, setGoogleClient] = useState<GoogleClientForm>({
    id: "",
    scope: google?.scope ?? "",
    secret: { kind: "paste", value: "" },
  });

  const [headers, setHeaders] = useState<HeaderRow[]>(
    () => draft?.headers?.map((row) => ({ ...row, id: newId() })) ?? [],
  );

  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string>();
  const [advanced, setAdvanced] = useState(false);
  const [clientId, setClientId] = useState("");
  const [secretName, setSecretName] = useState("");
  const [scope, setScope] = useState("");
  const [added, setAdded] = useState<Added>();
  const advancedId = useId();

  const secret = secretName.trim();

  const secretError =
    secret && !vaultName.test(secret)
      ? "Use a vault name: letters, digits, and _."
      : secret && !clientId.trim()
        ? "Add a Client ID for this client secret."
        : undefined;

  const advancedError = auth === "oauth" && !google ? secretError : undefined;
  const reused = reusedClientSecret(googleClient.secret, target.bot?.id);
  const pasted = googleClient.secret.kind === "paste" ? googleClient.secret.value.trim() : "";

  const googleReady =
    !google || (!!googleClient.id.trim() && !!googleClient.scope.trim() && !!(pasted || reused));

  const advancedSet = [
    clientId.trim() ? "Client ID" : "",
    secret ? "client secret" : "",
    scope.trim() ? "scope" : "",
  ].filter(Boolean);

  if (added) return <AddedMcpServer added={added} onClose={onClose} finalFocus={finalFocus} />;

  const headerError = auth === "header" ? checkMcpHeaders(headers) : undefined;

  const canSave =
    target.valid &&
    !saving &&
    mcpServerName.test(name.trim()) &&
    !!url.trim() &&
    googleReady &&
    !advancedError &&
    !headerError;

  async function submit() {
    if (!canSave) return;

    const body: McpServerInput = { name: name.trim(), url: url.trim() };

    if (google) {
      body.oauth = {
        clientId: googleClient.id.trim(),
        scope: googleClient.scope.trim().replace(/\s+/g, " "),
      };

      if (reused) body.oauth.clientSecret = `vault:${reused}`;
    } else if (auth === "oauth") {
      const config: NonNullable<McpServerInput["oauth"]> = {};

      if (clientId.trim()) config.clientId = clientId.trim();

      if (secret) config.clientSecret = `vault:${secret}`;

      if (scope.trim()) config.scope = scope.trim();

      body.oauth = config;
    }

    const { bot } = target;

    setSaving(true);
    setSaveError(undefined);

    try {
      await saveMcpDeclaration(bot?.id, body, auth === "header" ? headers : [], google ? pasted : undefined);
      // The POST decides the outcome. The status read that follows can fail on its own.
      setHeaders([]);

      if (google) setGoogleClient({ ...googleClient, secret: { kind: "paste", value: "" } });

      setAdded({ name: body.name, auth, savedAt: Date.now(), bot });

      if (bot) {
        void client.invalidateQueries({ queryKey: getBotIntegrationsQueryKey({ path: { botId: bot.id } }) });
      } else {
        void client.invalidateQueries({ queryKey: getSharedIntegrationsQueryKey() });
        void client.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }], refetchType: "none" });
      }
    } catch (error) {
      setSaveError(errorText(error));
    } finally {
      if (auth === "header" || (google && pasted))
        void client.invalidateQueries({ queryKey: [{ _id: "listVault" }] });
      setSaving(false);
    }
  }

  return (
    <AdaptiveOverlay
      title="Add MCP server"
      finalFocus={finalFocus}

      pending={saving}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={saving} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="add-mcp-server" disabled={!canSave}>
            {saving ? "Adding…" : "Add server"}
          </Button>
        </>
      }
    >
      <form
        id="add-mcp-server"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
      >
        <TargetField target={target} disabled={saving} />
        <Field label="Name" hint="Letters, digits, - and _.">
          {({ id, describedBy }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              value={name}
              onChange={(event) => setName(event.target.value)}
              pattern="[A-Za-z0-9_\-]{1,32}"
              maxLength={32}
              disabled={saving}
              autoComplete="off"
              required
              autoFocus
            />
          )}
        </Field>
        <Field
          label="Server URL"
          hint="Streamable HTTP. HTTPS, or HTTP on this computer. No user name, password, or query."
        >
          {({ id, describedBy }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              type="url"
              inputMode="url"
              value={url}
              readOnly={!!google}
              disabled={saving}
              onChange={(event) => setUrl(event.target.value)}
              autoComplete="off"
              required
            />
          )}
        </Field>
        {google ? (
          <GoogleMcpClientFields
            preset={google}
            botId={target.bot?.id}
            targetValid={target.valid}
            pending={saving}
            value={googleClient}
            onChange={setGoogleClient}
          />
        ) : (
          <div className="flex flex-col gap-1.5">
            <span aria-hidden className="text-xs font-medium text-foreground">
              Authentication
            </span>
            <RadioSegments
              label="Authentication"
              options={authOptions}
              value={auth}
              onChange={(value) => {
                if (!saving) setAuth(value);
              }}
              className="[&_button]:px-2 [&_button]:text-xs"
            />
            <p className="text-xs text-muted-foreground">
              {auth === "none"
                ? "For a public server. Dex sends no credentials."
                : auth === "oauth"
                  ? "You sign in to the server in this browser after you add it. Most servers need nothing else."
                  : "Dex sends these headers to this server. Check the URL before you enter secrets."}
            </p>
          </div>
        )}
        {auth === "header" ? (
          <div className="space-y-2">
            <McpHeaderFields rows={headers} onChange={setHeaders} disabled={saving} />
            {headerError ? <p className="text-xs text-muted-foreground">{headerError}</p> : null}
          </div>
        ) : null}
        {auth === "oauth" && !google ? (
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <Button
                type="button"
                size="xs"
                variant="ghost"
                aria-expanded={advanced}
                aria-controls={advancedId}
                onClick={() => setAdvanced((open) => !open)}
              >
                {advanced ? <ChevronDown aria-hidden /> : <ChevronRight aria-hidden />}
                Advanced options
              </Button>
              {!advanced && !advancedError && advancedSet.length ? (
                <span className="text-xs text-muted-foreground">{`Set: ${advancedSet.join(", ")}`}</span>
              ) : null}
            </div>
            {!advanced && advancedError ? (
              <p className="text-xs text-red">{`Check Advanced options. ${advancedError}`}</p>
            ) : null}
            {advanced ? (
              <div id={advancedId} className="flex flex-col gap-4 rounded-md border border-border p-3.5">
                <p className="text-xs text-muted-foreground">
                  Only for a provider that gave you a registered client.
                </p>
                <Field label="Client ID">
                  {({ id, describedBy }) => (
                    <Input
                      id={id}
                      aria-describedby={describedBy}
                      value={clientId}
                      onChange={(event) => setClientId(event.target.value)}
                      autoComplete="off"
                    />
                  )}
                </Field>
                <Field
                  label="Client secret vault name"
                  hint={
                    target.bot ? "Use a name from this Bot's Secrets." : "Use a name from shared Secrets."
                  }
                  error={secretError}
                >
                  {({ id, describedBy, invalid }) => (
                    <Input
                      id={id}
                      aria-describedby={describedBy}
                      aria-invalid={invalid || undefined}
                      value={secretName}
                      onChange={(event) => setSecretName(event.target.value)}
                      autoComplete="off"
                      spellCheck={false}
                    />
                  )}
                </Field>
                <Field label="Scope" hint="Otherwise Dex uses the scope that the server asks for.">
                  {({ id, describedBy }) => (
                    <Input
                      id={id}
                      aria-describedby={describedBy}
                      value={scope}
                      onChange={(event) => setScope(event.target.value)}
                      autoComplete="off"
                    />
                  )}
                </Field>
              </div>
            ) : null}
          </div>
        ) : null}
        {draft?.setupHint ? (
          <Note>
            <div className="space-y-1">
              <p>{draft.setupHint}</p>
              {docsUrl ? (
                <p>
                  <a
                    href={docsUrl}
                    target="_blank"
                    rel="noreferrer"
                    className="text-foreground underline underline-offset-2"
                  >
                    Server documentation
                  </a>
                </p>
              ) : null}
            </div>
          </Note>
        ) : docsUrl ? (
          <p className="text-xs text-muted-foreground">
            <a
              href={docsUrl}
              target="_blank"
              rel="noreferrer"
              className="text-foreground underline underline-offset-2"
            >
              Server documentation
            </a>
          </p>
        ) : null}
        {saveError ? <Failure title="Could not add the MCP server" error={saveError} /> : null}
      </form>
    </AdaptiveOverlay>
  );
}

function McpHeaderFields({
  rows,
  onChange,
  disabled,
}: {
  rows: HeaderRow[];
  onChange: (rows: HeaderRow[]) => void;
  disabled: boolean;
}) {
  return (
    <div className="space-y-3">
      {rows.map((row, index) => {
        const label = `Header ${index + 1}`;
        const secret = row.secret || requiresVault(row.name);

        const update = (next: Partial<McpHeaderDraft>) =>
          onChange(rows.map((header) => (header.id === row.id ? { ...header, ...next } : header)));

        return (
          <div key={row.id} className="space-y-3 rounded-md border border-border p-3">
            <Field label={`${label} name`}>
              {({ id }) => (
                <Input
                  id={id}
                  value={row.name}
                  onChange={(event) => update({ name: event.target.value })}
                  readOnly={row.required}
                  disabled={disabled}
                  autoComplete="off"
                  required
                />
              )}
            </Field>
            <Field
              label={`${label} value`}
              hint={
                row.prefix ? `${row.description ?? "Token"}. Format: ${row.prefix}{token}` : row.description
              }
            >
              {({ id, describedBy }) => (
                <Input
                  id={id}
                  aria-describedby={describedBy}
                  type={secret ? "password" : "text"}
                  autoComplete={secret ? "new-password" : "off"}
                  value={row.value}
                  onChange={(event) => update({ value: event.target.value })}
                  disabled={disabled}
                  required
                />
              )}
            </Field>
            <div className="flex items-center gap-3">
              <label className="flex items-center gap-2 text-xs text-muted-foreground">
                <Switch
                  checked={secret}
                  disabled={disabled || requiresVault(row.name) || (row.required && row.secret)}
                  onCheckedChange={(checked) => update({ secret: checked })}
                  aria-label={`${label} secret`}
                  size="sm"
                />
                Store in vault
              </label>
              {row.required ? null : (
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  disabled={disabled}
                  aria-label={`Remove ${label.toLowerCase()}`}
                  onClick={() => onChange(rows.filter((header) => header.id !== row.id))}
                >
                  Remove
                </Button>
              )}
            </div>
          </div>
        );
      })}
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={disabled}
        onClick={() => onChange([...rows, { id: newId(), name: "", value: "", secret: false }])}
      >
        <Plus aria-hidden /> Add header
      </Button>
    </div>
  );
}

/**
 * The POST confirms the save. A fresh read supplies status for the target used at submit time.
 */
function AddedMcpServer({
  added,
  onClose,
  finalFocus,
}: {
  added: Added;
  onClose: () => void;
  finalFocus: RefObject<HTMLButtonElement | null>;
}) {
  const { bot } = added;

  const integrations = useQuery({
    queryKey: bot ? getBotIntegrationsQueryKey({ path: { botId: bot.id } }) : getSharedIntegrationsQueryKey(),
    queryFn: async ({ signal }): Promise<SharedIntegrations> => {
      const { data } = bot
        ? await getBotIntegrations({ path: { botId: bot.id }, signal, throwOnError: true })
        : await getSharedIntegrations({ signal, throwOnError: true });

      return data;
    },
  });

  const scope = bot ? "agent" : "dex";
  const hasFreshStatus = integrations.dataUpdatedAt >= added.savedAt;

  const server = hasFreshStatus
    ? integrations.data?.servers.find((item) => item.name === added.name && item.scope === scope)
    : undefined;

  const authorize = useAuthorizeMcp(bot?.id);
  const canAuthorize = !!server?.oauth && server.state !== "disabled";

  return (
    <AdaptiveOverlay
      title={`Added ${added.name}`}
      finalFocus={finalFocus}
      description={
        bot
          ? `Saved for ${bot.name}. Other Bots do not change.`
          : "Saved as shared. Bots inherit it unless they override or disable it."
      }
      pending={authorize.isPending}
      onClose={onClose}
      footer={
        <>
          <Button
            variant={canAuthorize ? "secondary" : "default"}
            disabled={authorize.isPending}
            onClick={onClose}
          >
            Done
          </Button>
          {canAuthorize ? (
            <Button
              disabled={authorize.isPending}
              onClick={() =>
                authorize.mutate(
                  { name: added.name, scope },
                  {
                    onSuccess: (result) => {
                      if (result.completed) onClose();
                    },
                  },
                )
              }
            >
              {authorize.isPending
                ? "Starting…"
                : server?.oauth === "authorize"
                  ? "Authorize"
                  : "Reauthorize"}
            </Button>
          ) : null}
        </>
      }
    >
      {authorize.isError ? (
        <Failure error={authorize.error} title="Could not complete authorization" />
      ) : null}
      {authorize.isPending ? (
        <p role="status" className="text-xs text-muted-foreground">
          Waiting for browser authorization…
        </p>
      ) : integrations.isError ? (
        <Failure
          title="Could not load the server status"
          error={integrations.error}
          retry={() => void integrations.refetch()}
        >
          <p>The server is saved. Try again to read its status.</p>
          {bot ? (
            <Link
              to="/b/$botId/integrations"
              params={{ botId: bot.id }}
              className="mt-1 inline-block text-foreground underline"
            >
              {`Open ${bot.name} Integrations`}
            </Link>
          ) : null}
        </Failure>
      ) : server ? (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-xs font-medium text-foreground">{server.name}</span>
            <span className="flex-1" />
            <McpServerStatus server={server} botView={!!bot} />
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {canAuthorize
              ? "Next, authorize it. Dex opens the server's sign-in page and returns to Integrations."
              : bot
                ? "Dex connects when this Bot starts or reloads. The MCP list shows the connection."
                : "Bots that use this server connect when they start or reload."}
          </p>
        </>
      ) : !hasFreshStatus ? (
        // No list read since the save, or none at all. Wait for it before any idle or auth guidance.
        <p role="status" className="text-xs text-muted-foreground">
          Checking server status…
        </p>
      ) : bot ? (
        <Note>
          {`The server appears under MCP when ${bot.name} is idle.${added.auth === "oauth" ? " Authorize it there." : ""}`}
        </Note>
      ) : (
        <Failure title="The saved server is not in the list" retry={() => void integrations.refetch()} />
      )}
    </AdaptiveOverlay>
  );
}
