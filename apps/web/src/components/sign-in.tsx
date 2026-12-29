import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { createSessionMutation } from "../api/generated/@tanstack/react-query.gen";
import { claimAccount, recoverAccount } from "../api/generated/sdk.gen";
import { Button } from "./ui/button";
import { Field, Input } from "./form";
import { WorkspaceSettings } from "./workspace-settings";
import { FramedPage } from "./page";
import { errorText } from "../lib/queries";

const methods = {
  token: {
    label: "Access token",
    hint: "Use your personal token. For a single-user server, run dex token on the host.",
    submit: "Sign in",
  },
  claim: {
    label: "Claim code",
    hint: "Enter the one-time code your administrator sent you.",
    submit: "Claim account",
  },
  recover: {
    label: "Recovery code",
    hint: "Enter the recovery code you saved for this account.",
    submit: "Recover account",
  },
};

type Method = keyof typeof methods;

/** A correct access token sets the session cookie. */
export function SignIn() {
  const [token, setToken] = useState("");
  const [method, setMethod] = useState<Method>("token");
  const [issued, setIssued] = useState(false);
  const [recoveryCode, setRecoveryCode] = useState("");
  const signIn = useMutation({ ...createSessionMutation(), onSuccess: () => window.location.reload() });

  const redeem = useMutation({
    gcTime: 0,
    mutationFn: async () => {
      if (method === "recover") {
        const { data } = await recoverAccount({
          body: { recoveryCode: token.trim() },
          throwOnError: true,
        });

        setRecoveryCode(data.recoveryCode);
        setToken(data.token);
      } else {
        const { data } = await claimAccount({
          body: { claimCode: token.trim() },
          throwOnError: true,
        });

        setToken(data.token);
      }

      setIssued(true);
      setMethod("token");
    },
  });

  function select(next: Method) {
    setMethod(next);
    setToken("");
    redeem.reset();
    signIn.reset();
  }

  const pending = signIn.isPending || redeem.isPending;
  const error = method === "token" ? signIn.error : redeem.error;
  const { label, hint, submit } = methods[method];

  return (
    <FramedPage title="Sign in to dex">
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();

          if (pending) return;

          if (method !== "token") {
            redeem.mutate();

            return;
          }

          signIn.mutate({ body: { token: token.trim() } });
        }}
      >
        <Field
          label={label}
          hint={issued ? "Save this private token. You will need it to sign in again." : hint}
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
              autoComplete={issued ? "off" : method === "token" ? "current-password" : "one-time-code"}
              value={token}
              onChange={(event) => setToken(event.target.value)}
              required
            />
          )}
        </Field>
        {recoveryCode && (
          <Field
            label="New recovery code"
            hint="Save this code for your next recovery. The previous code has expired."
          >
            {({ id, describedBy }) => (
              <Input
                id={id}
                aria-describedby={describedBy}
                autoComplete="off"
                readOnly
                onFocus={(event) => event.currentTarget.select()}
                value={recoveryCode}
              />
            )}
          </Field>
        )}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={pending || token.trim() === ""}>
            {submit}
          </Button>
          {!issued &&
            (method === "token" ? (
              <>
                <Button type="button" variant="ghost" disabled={pending} onClick={() => select("claim")}>
                  Use a claim code
                </Button>
                <Button type="button" variant="ghost" disabled={pending} onClick={() => select("recover")}>
                  Use a recovery code
                </Button>
              </>
            ) : (
              <Button type="button" variant="ghost" disabled={pending} onClick={() => select("token")}>
                Use an access token
              </Button>
            ))}
        </div>
      </form>

      <WorkspaceSettings />
    </FramedPage>
  );
}
