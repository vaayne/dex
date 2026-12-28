import { useEffect, useState } from "react";

export function useForeground() {
  const [active, set] = useState(false);
  useEffect(() => {
    let focused = document.documentElement.dataset.windowFocused !== "false";

    const update = (event?: Event) => {
      if (event instanceof CustomEvent && event.type === "dex-native-window-focus") {
        focused = event.detail !== false;
      }

      set(navigator.onLine && !document.hidden && focused);
    };

    update();
    const events = ["online", "offline", "dex-native-window-focus"];
    events.forEach((e) => window.addEventListener(e, update));

    document.addEventListener("visibilitychange", update);

    return () => {
      document.removeEventListener("visibilitychange", update);
      events.forEach((e) => window.removeEventListener(e, update));
    };
  }, []);

  return active;
}
