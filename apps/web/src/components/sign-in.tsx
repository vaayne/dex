import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { createSessionMutation } from "../api/generated/@tanstack/react-query.gen";
import { WorkspaceSettings } from "./workspace-settings";
import { TokenSignInFields, WorkspaceAccessCard } from "./workspace-access";
import { errorText } from "../lib/queries";

/** Shown when dex requires the access token. A correct token sets the session cookie. */
export function SignIn() {
  const [token, setToken] = useState("");
  const signIn = useMutation({ ...createSessionMutation(), onSuccess: () => window.location.reload() });
  const error = signIn.error ? errorText(signIn.error) : undefined;

  return (
    <main className="flex min-h-dvh w-full flex-col items-center justify-center gap-4 bg-background p-4 sm:p-6">
      <WorkspaceAccessCard title="Sign in to dex" subtitle={window.location.host || undefined}>
        <TokenSignInFields
          token={token}
          onTokenChange={setToken}
          onSubmit={() => signIn.mutate({ body: { token: token.trim() } })}
          pending={signIn.isPending}
          error={error}
        />
      </WorkspaceAccessCard>
      <div className="w-full max-w-md">
        <WorkspaceSettings />
      </div>
    </main>
  );
}
