import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { AgentHosts } from "../../../contract";
import { requests, useHub, type Tagged } from "../../hub";

const catalogKey = ["config", "catalog"] as const;
const agentsKey = ["agents"] as const;
const minute = 60_000;

/** Each machine's inventory and skill folders by machine. A worker scans once a minute, so this asks as often. */
export function useAgentHosts() {
  const client = useQueryClient();
  const { data } = useQuery({
    queryKey: agentsKey,
    // The held reply goes with the request, so an unchanged one comes back as a 304 without a body.
    queryFn: ({ signal }) => requests.agents(client.getQueryData<Tagged<AgentHosts>>(agentsKey), signal),
    staleTime: minute,
    refetchInterval: minute,
  });
  return new Map(data?.data.hosts.map((host) => [host.id, host]));
}

export function useCatalog() {
  const { real } = useHub();
  const client = useQueryClient();
  const connected = !!real?.config;
  const { data, error, isFetching } = useQuery({
    queryKey: catalogKey,
    queryFn: ({ signal }) => requests.config(signal),
    enabled: connected,
    staleTime: minute,
    gcTime: 5 * minute,
    refetchInterval: minute,
  });
  return {
    catalog: data,
    error,
    connected,
    refreshing: isFetching,
    refresh: () => client.invalidateQueries({ queryKey: catalogKey }),
  };
}

// A file read at a commit never changes, so it is fetched once per baseline.
export function useFile(base: string, path: string, enabled: boolean) {
  return useQuery({
    queryKey: ["config", "file", base, path],
    queryFn: ({ signal }) => requests.configFile(base, path, signal),
    enabled: enabled && !!path,
    staleTime: Infinity,
  });
}
