import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { createSessionMutation } from "../api/generated/@tanstack/react-query.gen";
import { claimAccount } from "../api/generated/sdk.gen";
import { Button } from "./ui/button";
import { Field, Input } from "./form";
import { WorkspaceSettings } from "./workspace-settings";
import { FramedPage } from "./page";
import { errorText } from "../lib/queries";

/** Shown when dex requires the access token. A correct token sets the session cookie. */
export function SignIn() {
  const [token, setToken] = useState("");
  const signIn = useMutation({ ...createSessionMutation(), onSuccess: () => window.location.reload() });
  const [claiming, setClaiming] = useState(false);
  const [issued, setIssued] = useState(false);

  const claim = useMutation({
    mutationFn: async () => {
      const { data } = await claimAccount({ body: { claimCode: token.trim() }, throwOnError: true });
      setToken(data.token);
      setIssued(true);
      setClaiming(false);
    },
  });

  const pending = signIn.isPending || claim.isPending;
  const error = claiming ? claim.error : signIn.error;

  return (
    <FramedPage title="Sign in to dex">
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();

          if (pending) return;

          if (claiming) {
            claim.mutate();

            return;
          }

          signIn.mutate({ body: { token: token.trim() } });
        }}
      >
        <Field
          label={claiming ? "Claim code" : "Access token"}
          hint={
            claiming
              ? "Enter the one-time code your administrator sent you."
              : issued
                ? "Save this private token now. You will need it to sign in again."
                : "Use your personal token. For a single-user server, run dex token on the host."
          }
          error={error ? errorText(error) : undefined}
        >
          {({ id, describedBy, invalid }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              aria-invalid={invalid || undefined}
              className="pointer-coarse:text-base"
              type={issued ? "text" : "password"}
              readOnly={issued || pending}
              onFocus={(event) => {
                if (issued) event.currentTarget.select();
              }}
              autoComplete={claiming ? "one-time-code" : issued ? "off" : "current-password"}
              value={token}
              onChange={(event) => setToken(event.target.value)}
              required
            />
          )}
        </Field>
        <div>
          <Button type="submit" disabled={pending || token.trim() === ""}>
            {claiming ? "Claim account" : "Sign in"}
          </Button>
          {!issued && (
            <Button
              type="button"
              variant="ghost"
              disabled={pending}
              onClick={() => {
                setClaiming(!claiming);
                setToken("");
                claim.reset();
                signIn.reset();
              }}
            >
              {claiming ? "Use an access token" : "Use a claim code"}
            </Button>
          )}
        </div>
      </form>

      <WorkspaceSettings />
    </FramedPage>
  );
}
