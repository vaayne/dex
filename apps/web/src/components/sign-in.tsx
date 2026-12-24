import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { createSessionMutation } from "../api/generated/@tanstack/react-query.gen";
import { Button } from "./ui/button";
import { Field, Input } from "./form";
import { WorkspaceSettings } from "./workspace-settings";
import { FramedPage } from "./page";
import { errorText } from "../lib/queries";

/** Shown when dex requires the access token. A correct token sets the session cookie. */
export function SignIn() {
  const [token, setToken] = useState("");
  const signIn = useMutation({ ...createSessionMutation(), onSuccess: () => window.location.reload() });
  const error = signIn.error ? errorText(signIn.error) : undefined;

  return (
    <FramedPage title="Sign in to dex">
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          signIn.mutate({ body: { token: token.trim() } });
        }}
      >
        <Field
          label="Access token"
          hint="Run dex token on the host, or use DEX_TOKEN if configured."
          error={error}
        >
          {({ id, describedBy, invalid }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              aria-invalid={invalid || undefined}
              className="pointer-coarse:text-base"
              type="password"
              autoComplete="current-password"
              value={token}
              onChange={(event) => setToken(event.target.value)}
              required
            />
          )}
        </Field>
        <div>
          <Button type="submit" disabled={signIn.isPending || token.trim() === ""}>
            Sign in
          </Button>
        </div>
      </form>

      <WorkspaceSettings />
    </FramedPage>
  );
}
