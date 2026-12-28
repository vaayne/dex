export const loadBoardPage = () => import("../routes/board");
export const loadBotsPage = () => import("../routes/bots");
export const loadSessionsPage = () => import("../routes/sessions");
export const loadIntegrationsPage = () => import("../routes/integrations");
export const loadTaskDetailPage = () => import("../routes/task-detail");
export const loadArtifactsPage = () => import("../routes/artifacts");
export const loadAutomationsPage = () => import("../routes/automations");
export const loadBotPage = () => import("../routes/bot");
export const loadGeneralSettingsPage = () => import("../routes/general-settings");
export const loadPromptsPage = () => import("../routes/prompts");
export const loadUsersPage = () => import("../routes/users");
export const loadSettingsIndexPage = () => import("../routes/settings-index");
export const loadProvidersPage = () => import("../routes/providers");
export const loadChannelPage = () => import("../routes/channels");
export const loadBotIntegrationsPage = () => import("../routes/skills");
export const loadRunnersPage = () => import("../routes/runners");
export const loadAboutPage = () => import("../routes/about");
export const loadEventPage = () => import("../routes/event");

let corePreload: Promise<void> | undefined;

/**
 * Warm the JS chunks for primary navigation screens during idle time.
 * Intentionally excludes loadTaskDetailPage so Board task-row hover preloading
 * retains its on-demand contract.
 */
export function preloadCoreRoutes(): Promise<void> {
  corePreload ??= warmCoreRoutes();

  return corePreload;
}

async function warmCoreRoutes() {
  for (const load of [
    loadBoardPage,
    loadSettingsIndexPage,
    loadGeneralSettingsPage,
    loadProvidersPage,
    loadRunnersPage,
    loadPromptsPage,
    loadAboutPage,
    loadIntegrationsPage,
    loadArtifactsPage,
    loadBotsPage,
    loadBotPage,
    loadSessionsPage,
    loadAutomationsPage,
  ]) {
    // eslint-disable-next-line no-await-in-loop -- Parallel warmup can block the active chat stream.
    await load().catch(() => undefined);
  }
}
