import { useQuery, useQueryClient } from "@tanstack/react-query";
import { requests, useHub } from "../../hub";

const catalogKey = ["config", "catalog"] as const;
const minute = 60_000;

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
