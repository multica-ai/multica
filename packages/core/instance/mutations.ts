import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { UpdateInstanceSSORequest } from "../types";
import { instanceKeys } from "./queries";

export function useUpdateInstanceSSO() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (data: UpdateInstanceSSORequest) => api.updateInstanceSSO(data),
    onSuccess: (saved) => {
      qc.setQueryData(instanceKeys.sso(), saved);
    },
  });
}

export function useTestInstanceSSO() {
  return useMutation({
    mutationFn: (issuerUrl: string) => api.testInstanceSSO(issuerUrl),
  });
}
