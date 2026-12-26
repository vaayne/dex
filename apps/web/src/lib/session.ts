import { useSyncExternalStore } from "react";
import { client } from "../api/generated/client.gen";
import { getHealth } from "../api/generated/sdk.gen";
import { hasNativeBridge, postNativeHost } from "./native-host";
import { queryClient } from "./queries";
import { clearPersistedQueryCache } from "./query-cache";
import { clearAllSessionPreviews } from "./session-preview-cache";

// The API answers 401 when dex requires the access token and the browser has no session cookie.
let signedOut = false;
const listeners = new Set<() => void>();

client.interceptors.response.use((response) => {
  if (response.status === 401 && !signedOut) {
    signedOut = true;
    clearAllSessionPreviews();
    clearPersistedQueryCache(queryClient);

    if (hasNativeBridge()) reportNativeAuthRequired();

    for (const listener of listeners) listener();
  }

  return response;
});

export function reportNativeAuthRequired() {
  postNativeHost({ op: "authRequired" });
}

export function useSignedOut(): boolean {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);

      return () => listeners.delete(listener);
    },
    () => signedOut,
  );
}

// EventSource does not report the HTTP status of a failed stream. A request through the client
// does, and a 401 shows the sign-in form.
export function checkSession(): void {
  void getHealth();
}
