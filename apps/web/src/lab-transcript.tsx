import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { Item } from "./api/generated/types.gen";
import { Transcript } from "./components/bot/transcript";
import { BotContext } from "./lib/bot-scope";
import { postNativeHost } from "./lib/native-host";

type Frame = {
  generation: number;
  botId: string;
  sessionId: number;
  items: Item[];
  running: boolean;
};

// The local host owns the stream. Never mount the workspace routes or open a second reader.
export function LabTranscript() {
  const [frame, setFrame] = useState<Frame>();
  const scroll = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const generation = useRef(0);

  useEffect(() => {
    const receive = (event: Event) => {
      if (!(event instanceof CustomEvent)) return;
      const next: Frame = event.detail;
      setFrame((current) => (current && current.generation > next.generation ? current : next));
    };

    window.addEventListener("dex-native-transcript", receive);
    postNativeHost({ op: "ready", embedded: false });

    return () => window.removeEventListener("dex-native-transcript", receive);
  }, []);

  useLayoutEffect(() => {
    const pane = scroll.current;

    if (!frame) return;

    if (generation.current !== frame.generation) {
      generation.current = frame.generation;
      follow.current = true;
    }

    if (pane && follow.current) pane.scrollTop = pane.scrollHeight;
  }, [frame]);

  return (
    <div
      ref={scroll}
      className="h-dvh overflow-y-auto bg-background px-5 py-4"
      onScroll={({ currentTarget: pane }) => {
        follow.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < 48;
      }}
      onClickCapture={(event) => {
        if (event.target instanceof Element && event.target.closest("a")) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}
    >
      {frame && (
        <BotContext.Provider value={frame.botId}>
          <Transcript
            key={frame.generation}
            sessionId={frame.sessionId}
            items={frame.items}
            running={frame.running}
            retry={() => {}}
            canRetry={false}
          />
        </BotContext.Provider>
      )}
    </div>
  );
}
