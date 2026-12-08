import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api } from "../api";
import { useWorkspaceId } from "../hooks";
import type { ChatFolder, ChatSession } from "../types";
import { chatKeys } from "./queries";

export function useChatFolders() {
  const wsId = useWorkspaceId();
  const scope = { workspaceId: wsId };
  const client = useQueryClient();
  const folderKey = [...chatKeys.all(wsId), "folders"];
  const folders = useQuery({
    queryKey: folderKey,
    queryFn: () => api.listChatFolders(scope),
    enabled: !!wsId,
  });

  const save = useMutation({
    mutationFn: ({ name, id }: { name: string; id?: string }) => api.saveChatFolder(scope, name, id),
    onSuccess: (folder, { id }) => {
      client.setQueryData<ChatFolder[]>(folderKey, (previous) => {
        const current = previous ?? [];
        return id ? current.map((item) => item.id === id ? folder : item) : [...current, folder];
      });
      void client.invalidateQueries({ queryKey: folderKey });
    },
  });

  const remove = useMutation({
    mutationFn: (id: string) => api.deleteChatFolder(scope, id),
    onSuccess: (_, id) => {
      client.setQueryData<ChatFolder[]>(folderKey, (previous) => previous?.filter((folder) => folder.id !== id));
      client.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (previous) =>
        previous?.map((session) => session.folder_id === id ? { ...session, folder_id: null } : session),
      );
      void client.invalidateQueries({ queryKey: folderKey });
      void client.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });

  const move = useMutation({
    mutationFn: ({ sessionId, folderId }: { sessionId: string; folderId: string | null }) =>
      api.moveChatSession(scope, sessionId, folderId),
    onSuccess: (_, { sessionId, folderId }) => {
      client.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (previous) =>
        previous?.map((session) => session.id === sessionId ? { ...session, folder_id: folderId } : session),
      );
    },
    onSettled: (_, error) => {
      if (error) void client.invalidateQueries({ queryKey: folderKey });
      void client.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });

  return { folders: folders.data ?? [], error: folders.isError, retry: folders.refetch, save, remove, move };
}
