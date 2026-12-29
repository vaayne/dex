import { useQuery } from "@tanstack/react-query";
import { getHealthOptions, listDockerRunnerHostsQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { listDockerRunnerHosts } from "../api/generated/sdk.gen";

export const taskRunnerWorkdir = "/home/dex/workspace";
export const collaboratorHint = "Bots share read and write access in the container as UID 10001.";

export function useTaskDockerHosts(enabled = true) {
  const health = useQuery(getHealthOptions());
  const isAdmin = health.data?.role === "admin";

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
    enabled: enabled && isAdmin,
  });
}
