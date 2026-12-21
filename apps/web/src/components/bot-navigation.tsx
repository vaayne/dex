import { useMutation } from "@tanstack/react-query";
import { Maximize2, Minimize2 } from "lucide-react";
import { createBotSession } from "../api/generated/sdk.gen";
import { useApp } from "../lib/app-state";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { errorText, refreshSessions } from "../lib/queries";
import { Button } from "./ui/button";

export function useNewSession(open: (botId: string, id: number) => void) {
  const { notify } = useApp();

  return useMutation({
    mutationFn: async (botId: string) =>
      (await createBotSession({ path: { botId }, throwOnError: true })).data,
    onSuccess: async (session, botId) => {
      await refreshSessions(botId);
      open(botId, session.id);
    },
    onError: (cause) => notify(`Could not open a new session. ${errorText(cause)}`),
  });
}

export function ChatWidthButton({ className }: { className?: string }) {
  const wide = useChatWidth() === "wide";
  const label = wide ? "Use centered reading width" : "Use wide reading width";

  return (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-pressed={wide}
      aria-label={label}
      title={label}
      onClick={() => toggleChatWidth()}
      className={
        className ?? "hidden size-8 shrink-0 text-muted-foreground hover:text-foreground lg:inline-flex"
      }
    >
      {wide ? <Minimize2 className="size-4" aria-hidden /> : <Maximize2 className="size-4" aria-hidden />}
    </Button>
  );
}
