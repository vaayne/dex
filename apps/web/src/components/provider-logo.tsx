import type { Provider } from "../api/generated/types.gen";
import { Gauge, Globe } from "lucide-react";
import { cn } from "../lib/utils";

export type ProviderKind =
  | "codex"
  | "claude"
  | "antigravity"
  | "gemini"
  | "deepseek"
  | "cursor"
  | "opencode"
  | "openai"
  | "openrouter"
  | "http"
  | "unknown";

type Props = { kind: ProviderKind; className?: string };

const paths: Partial<Record<ProviderKind, string>> = {
  codex:
    "M9.205 8.658v-2.26c0-.19.072-.333.238-.428l4.543-2.616c.619-.357 1.356-.523 2.117-.523 2.854 0 4.662 2.212 4.662 4.566 0 .167 0 .357-.024.547l-4.71-2.759a.797.797 0 00-.856 0l-5.97 3.473zm10.609 8.8V12.06c0-.333-.143-.57-.429-.737l-5.97-3.473 1.95-1.118a.433.433 0 01.476 0l4.543 2.617c1.309.76 2.189 2.378 2.189 3.948 0 1.808-1.07 3.473-2.76 4.163zM7.802 12.703l-1.95-1.142c-.167-.095-.239-.238-.239-.428V5.899c0-2.545 1.95-4.472 4.591-4.472 1 0 1.927.333 2.712.928L8.23 5.067c-.285.166-.428.404-.428.737v6.898zM12 15.128l-2.795-1.57v-3.33L12 8.658l2.795 1.57v3.33L12 15.128z",
  cursor:
    "M22.106 5.68L12.5.135a.998.998 0 00-.998 0L1.893 5.68a.84.84 0 00-.419.726v11.186c0 .3.16.577.42.727l9.607 5.547a.999.999 0 00.998 0l9.608-5.547a.84.84 0 00.42-.727V6.407a.84.84 0 00-.42-.726zm-.603 1.176L12.228 22.92c-.063.108-.228.064-.228-.061V12.34a.59.59 0 00-.295-.51l-9.11-5.26c-.107-.062-.063-.228.062-.228h18.55c.264 0 .428.286.296.514z",
  opencode: "M16 6H8v12h8V6zm4 16H4V2h16v20z",
  openrouter:
    "M18.654 3.87a5.087 5.087 0 110 10.174L23.7 19.09c.64.641.187 1.737-.72 1.737H8.48a8.479 8.479 0 010-16.958h10.175zM8.479 7.26a5.087 5.087 0 100 10.176 5.087 5.087 0 000-10.175z",
};

export function ProviderLogo({ kind, className }: Props) {
  if (kind === "http") return <Globe className={className} aria-hidden />;

  if (kind === "unknown") return <Gauge className={className} aria-hidden="true" />;

  if (
    kind === "openai" ||
    kind === "claude" ||
    kind === "antigravity" ||
    kind === "gemini" ||
    kind === "deepseek"
  ) {
    return (
      <img
        src={`/assets/providers/${kind === "openai" ? kind : kind + "-color"}.svg`}
        alt=""
        aria-hidden="true"
        className={cn("size-4 shrink-0", kind === "openai" && "dark:invert", className)}
      />
    );
  }

  return (
    <svg
      viewBox="0 0 24 24"
      className={cn("size-4 shrink-0 text-foreground", className)}
      aria-hidden="true"
      fill="currentColor"
    >
      <path d={paths[kind]} />
    </svg>
  );
}

export function providerKind(provider?: Pick<Provider, "id" | "name" | "args">): ProviderKind {
  const value = [provider?.id, provider?.name, provider?.args].filter(Boolean).join(" ").toLowerCase();

  if (value.includes("antigravity")) return "antigravity";

  if (value.includes("codex")) return "codex";

  if (value.includes("openai")) return "openai";

  if (value.includes("openrouter")) return "openrouter";

  if (value.includes("claude") || value.includes("anthropic")) return "claude";

  if (value.includes("gemini") || provider?.id === "google") return "gemini";

  if (value.includes("deepseek")) return "deepseek";

  if (value.includes("cursor")) return "cursor";

  if (value.includes("opencode")) return "opencode";

  return "unknown";
}
