import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  listUsersOptions,
  setUserGrantMutation,
  updateAccountMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { createUser } from "../api/generated/sdk.gen";
import { Failure, Loading } from "../components/feedback";
import { Panel, Section, SettingRow } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Switch } from "../components/ui/switch";

const kinds = [
  ["bot", "Bots"],
  ["provider", "Providers"],
  ["runner", "Runners"],
] as const;

export function UsersPage() {
  const list = useQuery({ ...listUsersOptions(), retry: false, gcTime: 0 });
  const [selected, select] = useState("");
  const [name, setName] = useState("");
  const [admin, setAdmin] = useState(false);
  const [code, setCode] = useState("");

  const update = useMutation({
    ...updateAccountMutation(),
    onSuccess: async () => {
      await list.refetch();
    },
  });

  const grant = useMutation({
    ...setUserGrantMutation(),
    onSuccess: async () => {
      await list.refetch();
    },
  });

  const create = useMutation({
    mutationFn: async () => {
      const { data } = await createUser({
        body: { name: name.trim(), role: admin ? "admin" : "user" },
        throwOnError: true,
      });

      setCode(data.claimCode);
      setName("");
      setAdmin(false);
    },
    onSuccess: async () => {
      await list.refetch();
    },
  });

  const user = list.data?.users.find((u) => u.id === selected);

  const lastAdmin =
    user?.role === "admin" &&
    !user.disabled &&
    list.data?.users.filter((u) => u.role === "admin" && !u.disabled).length === 1;

  return (
    <SettingsPage page="/settings/users" title="Users">
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <Failure title="Could not load users" error={list.error} retry={() => void list.refetch()} />
      ) : user ? (
        <>
          <Section
            title={user.name}
            action={
              <Button
                variant="outline"
                onClick={() => {
                  grant.reset();
                  update.reset();
                  select("");
                }}
              >
                All users
              </Button>
            }
          >
            <Panel>
              <SettingRow first label="Administrator" inline>
                <Switch
                  aria-label="Administrator"
                  checked={user.role === "admin"}
                  disabled={update.isPending || lastAdmin}
                  onCheckedChange={(enabled) =>
                    update.mutate({ path: { userId: user.id }, body: { role: enabled ? "admin" : "user" } })
                  }
                />
              </SettingRow>
              <SettingRow
                label="Account enabled"
                hint="Suspension revokes existing logins. After access is restored, the user must recover the account."
                inline
              >
                <Switch
                  aria-label="Account enabled"
                  checked={!user.disabled}
                  disabled={update.isPending || lastAdmin}
                  onCheckedChange={(enabled) =>
                    update.mutate({ path: { userId: user.id }, body: { disabled: !enabled } })
                  }
                />
              </SettingRow>
            </Panel>
            {update.isError ? <Failure title="Could not update the account" error={update.error} /> : null}
            {grant.isError ? <Failure title="Could not update access" error={grant.error} /> : null}
          </Section>
          {kinds.map(([kind, title]) => {
            const resources = list.data.resources.filter((r) => r.kind === kind && r.ownerId !== user.id);

            return (
              <Section key={kind} title={title}>
                <Panel>
                  {resources.length === 0 ? (
                    <p className="p-4 text-sm text-muted-foreground">No shared resources</p>
                  ) : (
                    resources.map((r, i) => {
                      const checked = r.users.includes(user.id);
                      const busy = kind === "runner" && !checked && r.users.length > 0;

                      return (
                        <SettingRow
                          key={r.id}
                          first={i === 0}
                          label={r.name}
                          hint={
                            busy
                              ? "Assigned to another user"
                              : list.data.users.find((u) => u.id === r.ownerId)?.name
                          }
                          inline
                        >
                          <Switch
                            aria-label={r.name}
                            checked={checked}
                            disabled={grant.isPending || busy || user.disabled}
                            onCheckedChange={(allow) =>
                              grant.mutate({ body: { kind, resourceId: r.id, userId: user.id, allow } })
                            }
                          />
                        </SettingRow>
                      );
                    })
                  )}
                </Panel>
              </Section>
            );
          })}
        </>
      ) : (
        <>
          <Section title="Add user">
            <Panel>
              {code ? (
                <SettingRow
                  first
                  label="Claim code"
                  hint="Send this code privately. The recipient has 15 minutes to claim the account once on the sign-in page."
                >
                  <Input
                    aria-label="Claim code"
                    value={code}
                    readOnly
                    onFocus={(e) => e.currentTarget.select()}
                  />
                  <Button
                    onClick={() => {
                      setCode("");
                      void list.refetch();
                    }}
                  >
                    Done
                  </Button>
                </SettingRow>
              ) : (
                <>
                  <SettingRow first label="Name" htmlFor="user-name">
                    <Input
                      id="user-name"
                      value={name}
                      maxLength={128}
                      onChange={(e) => setName(e.target.value)}
                    />
                  </SettingRow>
                  <SettingRow label="Administrator" inline>
                    <Switch aria-label="Administrator" checked={admin} onCheckedChange={setAdmin} />
                  </SettingRow>
                  <SettingRow label="Account" inline>
                    <Button
                      variant="accent"
                      disabled={create.isPending || !name.trim()}
                      onClick={() => create.mutate()}
                    >
                      Create claim code
                    </Button>
                  </SettingRow>
                </>
              )}
            </Panel>
            {create.isError ? <Failure title="Could not create user" error={create.error} /> : null}
          </Section>
          <Section title="Manage access">
            <Panel>
              {list.data.users.map((u) => (
                <Button
                  key={u.id}
                  variant="ghost"
                  className="w-full justify-between"
                  disabled={!!code}
                  onClick={() => select(u.id)}
                >
                  <span>{u.name}</span>
                  <span className="text-muted-foreground">{u.disabled ? "Disabled" : u.role}</span>
                </Button>
              ))}
            </Panel>
          </Section>
        </>
      )}
    </SettingsPage>
  );
}
