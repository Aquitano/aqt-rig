import { useQuery, useQueryClient } from "@tanstack/react-query";
import { live, requests, useHub } from "../../hub";
import { sampleCatalog, sampleFiles } from "./sample";

const catalogKey = ["config", "catalog"] as const;
const minute = 60_000;

export function useCatalog() {
  const { real } = useHub();
  const client = useQueryClient();
  const connected = live && !!real?.config;
  const { data, error, isFetching } = useQuery({
    queryKey: catalogKey,
    queryFn: ({ signal }) => requests.config(signal),
    enabled: connected,
    staleTime: minute,
    gcTime: 5 * minute,
    refetchInterval: minute,
  });
  return {
    catalog: live ? data : sampleCatalog,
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
    queryFn: ({ signal }) => (live ? requests.configFile(base, path, signal) : { text: sampleFiles[path] }),
    enabled: enabled && !!path,
    staleTime: Infinity,
  });
}
