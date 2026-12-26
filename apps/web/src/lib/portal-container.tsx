import { createContext, useContext } from "react";

export const PortalContainerContext = createContext<HTMLElement | undefined>(undefined);

export function usePortalContainer(): HTMLElement | undefined {
  return useContext(PortalContainerContext);
}

export type OverlayQueryRoot = Pick<ParentNode, "querySelector">;

const surfaceRoots = new Set<OverlayQueryRoot>();

/**
 * Registers an embedded Web Surface root container (typically inside an open
 * ShadowRoot) so global helpers such as `hasOpenOverlay()` can inspect popups
 * portaled into the Shadow DOM.
 */
export function registerSurfaceRoot(root: OverlayQueryRoot): () => void {
  surfaceRoots.add(root);

  return () => {
    surfaceRoots.delete(root);
  };
}

export function activeSurfaceRoots(): readonly OverlayQueryRoot[] {
  return Array.from(surfaceRoots);
}

/**
 * Resolves the deepest focused element, piercing open ShadowRoots. Pass a node
 * inside a component subtree to start from its owning ShadowRoot when present.
 */
export function deepActiveElement(scope?: Node | null): Element | null {
  const rootNode = scope?.getRootNode?.();
  const ShadowRootCtor = globalThis.ShadowRoot;

  let active: Element | null =
    rootNode && ShadowRootCtor && rootNode instanceof ShadowRootCtor
      ? rootNode.activeElement
      : (globalThis.document?.activeElement ?? null);

  while (active?.shadowRoot?.activeElement) {
    active = active.shadowRoot.activeElement;
  }

  return active;
}
