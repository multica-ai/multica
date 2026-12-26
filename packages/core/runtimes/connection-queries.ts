import {
  queryOptions,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { runtimeKeys } from "./queries";
import { workspaceKeys } from "../workspace/queries";
import { agentTaskSnapshotKeys } from "../agents/queries";
interface ConnectionApi<Input, Connection, Item> {
  get(wsId: string): Promise<Connection>;
  save(wsId: string, input: Input): Promise<Connection>;
  resume(wsId: string, input: Input): Promise<Connection>;
  check(wsId: string, input: Input): Promise<void>;
  stop(wsId: string): Promise<Connection>;
  disconnect(wsId: string, expectedAgentIds: string[]): Promise<Connection>;
  agents(wsId: string): Promise<Item[]>;
}

export function connectionQueries<Input, Connection, Item>(
  providerKey: string,
  api: ConnectionApi<Input, Connection, Item>,
) {
  const key = (wsId: string) => [providerKey, wsId] as const;
  const options = (wsId: string) => queryOptions({
    queryKey: key(wsId),
    queryFn: () => api.get(wsId),
    refetchInterval: 5000,
  });

  function useConnectionMutation<Variables>(
    wsId: string,
    operation: (wsId: string, variables: Variables) => Promise<Connection>,
  ) {
    const qc = useQueryClient();
    return useMutation({
      mutationFn: (variables: Variables) => operation(wsId, variables),
      onSuccess: (data) => {
        qc.setQueryData(key(wsId), data);
        void qc.invalidateQueries({ queryKey: [...key(wsId), "agents"] });
        void qc.invalidateQueries({ queryKey: [...key(wsId), "environments"] });
        void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
      },
    });
  }

  function useSave(wsId: string) { return useConnectionMutation(wsId, api.save); }
  function useResume(wsId: string) { return useConnectionMutation(wsId, api.resume); }
  function useStop(wsId: string) { return useConnectionMutation<void>(wsId, api.stop); }
  function useCheck(wsId: string) {
    return useMutation({ mutationFn: (input: Input) => api.check(wsId, input) });
  }
  function useDisconnect(wsId: string) {
    const qc = useQueryClient();
    return useMutation({
      mutationFn: (ids: string[]) => api.disconnect(wsId, ids),
      onSuccess: (data) => { qc.setQueryData(key(wsId), data); },
      onSettled: () => {
        void qc.invalidateQueries({ queryKey: key(wsId) });
        void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
        void qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
        void qc.invalidateQueries({ queryKey: agentTaskSnapshotKeys.all(wsId) });
      },
    });
  }
  const agentsOptions = (wsId: string) => queryOptions({
    queryKey: [...key(wsId), "agents"],
    queryFn: () => api.agents(wsId),
    staleTime: 30_000,
  });
  return { key, options, agentsOptions, useSave, useResume, useStop, useCheck, useDisconnect };
}
