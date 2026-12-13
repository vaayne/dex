import { useMutation, useQuery } from "@tanstack/react-query";
import {
  getProviderQuotaQueryKey,
  getProviderUpdateOptions,
  getProviderUpdateQueryKey,
  updateProviderMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { errorText, queryClient, refreshSettings } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { Spinner } from "./feedback";
import { Button } from "./ui/button";

// The check asks npm once per page visit. A CLI that npm did not install shows no button.
export function ProviderUpdate({ providerId, name }: { providerId: string; name: string }) {
  const { notify } = useApp();
  const path = { path: { providerId } };

  const check = useQuery({
    ...getProviderUpdateOptions(path),
    staleTime: 10 * 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  });

  const update = useMutation({
    ...updateProviderMutation(),
    onSuccess: async (result) => {
      queryClient.setQueryData(getProviderUpdateQueryKey(path), result);
      await Promise.all([
        refreshSettings(),
        queryClient.invalidateQueries({ queryKey: getProviderQuotaQueryKey(path) }),
      ]);
      notify(`${name}: ${result.package} is now ${result.current}.`);
    },
    onError: (error) => notify(`${name}: update failed. ${errorText(error)}`),
  });

  const status = check.data;

  if (!status?.available) return null;

  return (
    <Button
      size="xs"
      disabled={update.isPending}
      title={`${status.package} ${status.current} → ${status.latest}`}
      aria-label={`Update ${name} to ${status.latest}`}
      onClick={() => update.mutate(path)}
    >
      {update.isPending ? <Spinner /> : null}
      {update.isPending ? "Updating…" : `Update to ${status.latest}`}
    </Button>
  );
}
