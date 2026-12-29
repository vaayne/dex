import { useQuery } from "@tanstack/react-query";
import { listDockerRunnerHostsQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { listDockerRunnerHosts } from "../api/generated/sdk.gen";
import type { DockerRunnerHost } from "../api/generated/types.gen";

export const taskRunnerWorkdir = "/home/dex/workspace";
export const collaboratorHint = "Bots share read and write access in the container as UID 10001.";

export function resolveTaskRunnerSelection(
  selectedHostId: string,
  configuredHosts: readonly DockerRunnerHost[] | null | undefined,
  opts: { isFetching: boolean; isError: boolean },
) {
  const wantsDocker = selectedHostId !== "";

  const selectedHost = wantsDocker
    ? configuredHosts?.find((host) => host.runnerId === selectedHostId)
    : undefined;

  const selectedHostMissing =
    wantsDocker && !opts.isFetching && !opts.isError && configuredHosts !== undefined && !selectedHost;

  const canSubmitSelection = !wantsDocker || Boolean(selectedHost);

  return { wantsDocker, selectedHost, selectedHostMissing, canSubmitSelection };
}

export function useTaskDockerHosts(enabled = true) {
  return useQuery({
    queryKey: [...listDockerRunnerHostsQueryKey(), "task-owner"],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await listDockerRunnerHosts({ signal });

      if (response?.status === 403) return null;

      if (!data) throw error;

      return data.hosts;
    },
    retry: false,
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    enabled,
  });
}
