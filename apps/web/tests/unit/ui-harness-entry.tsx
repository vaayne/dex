import { StrictMode, useState } from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import {
  Outlet,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
  useParams,
} from "@tanstack/react-router";
import { getBotOptions } from "../../src/api/generated/@tanstack/react-query.gen";
import type { BotTemplate } from "../../src/api/generated/types.gen";
import { AppProvider, useApp } from "../../src/lib/app-state";
import { BotContext } from "../../src/lib/bot-scope";
import { queryClient } from "../../src/lib/queries";
import { BotCreateDialog } from "../../src/components/bot-create-dialog";
import { BotTemplatePanel, TemplatePicker } from "../../src/components/bot-template";
import { ContextInspector } from "../../src/components/context-inspector";
import { InstructionsEditor } from "../../src/components/instructions-editor";
import { TaskDetailPane } from "../../src/routes/task-detail";
import "../../src/styles.css";

export type Scenario =
  | { kind: "template-picker"; templates: BotTemplate[] }
  | { kind: "bot-create" }
  | { kind: "bot-template-panel"; botId: string; readOnly?: boolean }
  | { kind: "context-inspector"; botId: string; sessionId: number }
  | { kind: "task-detail"; taskKey: string };

declare global {
  interface Window {
    dexTestScenario: Scenario;
    dexTestInvalidateQueries?: () => Promise<void>;
  }
}

window.dexTestInvalidateQueries = () => queryClient.invalidateQueries();

function ScenarioView({ scenario }: { scenario: Scenario }) {
  switch (scenario.kind) {
    case "template-picker":
      return <TemplatePickerFixture templates={scenario.templates} />;
    case "bot-create":
      return <BotCreateDialog onClose={() => {}} />;
    case "bot-template-panel":
      return (
        <BotContext.Provider value={scenario.botId}>
          <TemplatePanelFixture botId={scenario.botId} readOnly={scenario.readOnly} />
        </BotContext.Provider>
      );
    case "context-inspector":
      return <ContextInspector botId={scenario.botId} sessionId={scenario.sessionId} />;
    case "task-detail":
      return <TaskDetailPane taskKey={scenario.taskKey} />;
  }
}

function TemplatePickerFixture({ templates }: { templates: BotTemplate[] }) {
  const [selected, setSelected] = useState("");

  return (
    <div className="max-w-xl p-4">
      <TemplatePicker templates={templates} value={selected} onChange={setSelected} />
      <output data-testid="selected-template">{selected || "blank"}</output>
    </div>
  );
}

function TemplatePanelFixture({ botId, readOnly }: { botId: string; readOnly?: boolean }) {
  const bot = useQuery(getBotOptions({ path: { botId } }));
  const { setDraft } = useApp();

  if (bot.isPending) return <p>Loading bot</p>;

  if (bot.isError || !bot.data) return <p role="alert">Could not load bot</p>;

  return (
    <div className="mx-auto max-w-3xl p-4">
      <BotTemplatePanel botId={botId} bot={bot.data} readOnly={readOnly} />
      <InstructionsEditor saved={bot.data} />
      <button
        type="button"
        hidden
        data-testid="simulate-draft-edit"
        onClick={() => setDraft({ instructions: "draft typed while applying" })}
      >
        Simulate draft edit
      </button>
    </div>
  );
}

function NavigatedBot() {
  const params = useParams({ strict: false });

  return <p data-testid="navigated-bot">{"botId" in params ? String(params.botId) : "none"}</p>;
}

const rootRoute = createRootRoute({
  component: function RootComponent() {
    return (
      <QueryClientProvider client={queryClient}>
        <AppProvider>
          <ScenarioView scenario={window.dexTestScenario} />
          <Outlet />
        </AppProvider>
      </QueryClientProvider>
    );
  },
});

const routeTree = rootRoute.addChildren([
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/b/$botId",
    component: NavigatedBot,
  }),
]);

const router = createRouter({
  routeTree,
  history: createMemoryHistory({ initialEntries: ["/"] }),
});

const container = document.getElementById("root");

if (!container) throw new Error("Missing #root");

createRoot(container).render(
  <StrictMode>
    <RouterProvider router={router} />
  </StrictMode>,
);
