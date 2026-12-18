import { useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { putBotAvatarImage } from "../api/generated/sdk.gen";
import { getBotQueryKey, listBotsQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { saveBot } from "../lib/bot";
import { queryClient } from "../lib/queries";
import { cn } from "../lib/utils";
import { Failure } from "./feedback";
import { Button } from "./ui/button";
import { BotAvatar, botAvatarSrc, botMascots, type BotAvatarChoice } from "./bot-avatar";

// The limits of the control: internal/bot.AvatarMaxSize and AvatarImageType.
const maxAvatarSize = 5 << 20;
const avatarTypes = new Set(["image/png", "image/jpeg", "image/webp"]);

/** The avatar row of Bot settings: a mascot grid, an upload, and a way back to the default. */
export function BotAvatarSettings({ bot }: { bot: BotAvatarChoice }) {
  const botId = useBotId();
  const file = useRef<HTMLInputElement>(null);
  const [notice, setNotice] = useState("");

  const choose = useMutation({
    mutationFn: (avatar: string) => saveBot(botId, (saved) => ({ ...saved, avatar })),
  });

  const upload = useMutation({
    mutationFn: async (image: File) => {
      await putBotAvatarImage({ path: { botId }, body: { file: image }, throwOnError: true });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getBotQueryKey({ path: { botId } }) }),
        queryClient.invalidateQueries({ queryKey: listBotsQueryKey() }),
      ]);
    },
  });

  const busy = choose.isPending || upload.isPending;
  const error = choose.error ?? upload.error;

  function picked(image: File | undefined) {
    if (!image) return;

    if (!avatarTypes.has(image.type)) {
      setNotice("The avatar must be a PNG, JPEG, or WebP image.");

      return;
    }

    if (image.size > maxAvatarSize) {
      setNotice("The avatar image is larger than 5 MB.");

      return;
    }

    setNotice("");
    upload.mutate(image);
  }

  return (
    <div className="px-4 py-3.5">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <span className="text-sm font-medium text-foreground">Avatar</span>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Shown everywhere this bot appears. PNG, JPEG, or WebP, at most 5 MB.
          </p>
        </div>
        <BotAvatar bot={bot} className="size-12 rounded-xl" />
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="secondary"
            size="sm"
            disabled={busy}
            onClick={() => file.current?.click()}
          >
            Upload image
          </Button>
          {bot.avatar ? (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={busy}
              onClick={() => choose.mutate("")}
            >
              Use default
            </Button>
          ) : null}
        </div>
        <input
          ref={file}
          type="file"
          accept="image/png,image/jpeg,image/webp"
          className="sr-only"
          aria-label="Upload an avatar image"
          onChange={(event) => {
            picked(event.target.files?.[0]);
            event.target.value = "";
          }}
        />
      </div>
      <div className="mt-3 grid grid-cols-8 gap-1.5 sm:grid-cols-12" aria-label="Mascot avatars">
        {botMascots.map((mascot) => {
          const selected = bot.avatar === `mascot:${mascot}`;

          return (
            <button
              key={mascot}
              type="button"
              aria-label={mascot}
              aria-pressed={selected}
              title={mascot}
              disabled={busy}
              onClick={() => choose.mutate(`mascot:${mascot}`)}
              className={cn(
                "aspect-square overflow-hidden rounded-lg outline-none transition-shadow disabled:opacity-60",
                selected
                  ? "shadow-[0_0_0_2px_var(--primary)]"
                  : "hover:shadow-[0_0_0_2px_var(--border)] focus-visible:shadow-[0_0_0_2px_var(--primary)]",
              )}
            >
              <img
                aria-hidden
                alt=""
                src={botAvatarSrc({ id: bot.id, name: bot.name, avatar: `mascot:${mascot}` })}
                className="size-full object-cover"
              />
            </button>
          );
        })}
      </div>
      {notice ? <p className="mt-2 text-xs text-red">{notice}</p> : null}
      {error ? (
        <div className="mt-3">
          <Failure title="Could not save avatar" error={error} />
        </div>
      ) : null}
    </div>
  );
}
