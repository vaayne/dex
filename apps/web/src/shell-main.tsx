import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles.css";
import { WorkspaceAccessSurface } from "./components/workspace-access";
import { applySavedTheme } from "./components/theme";
import { applyLayoutMode } from "./lib/layout";

applySavedTheme();

applyLayoutMode();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <WorkspaceAccessSurface />
  </StrictMode>,
);
