import { useCallback, useEffect, useRef, useState } from "react";

interface Catalog {
  data?: { id: string; name: string }[];
  mutate: (input: { token: string; baseUrl: string; signal?: AbortSignal }, callbacks?: {
    onSuccess: (items: { id: string; name: string }[]) => void;
  }) => void;
  reset: () => void;
}

export function useSavedEnvironmentName(
  { data, mutate }: Catalog, baseUrl: string, environmentId: string, enabled: boolean,
) {
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    mutate({ token: "", baseUrl, signal: controller.signal });
    return () => controller.abort();
  }, [enabled, baseUrl, environmentId, mutate]);
  return data?.find((item) => item.id === environmentId)?.name ?? environmentId;
}

export function useConnectionEnvironment(
  { data, mutate, reset }: Catalog,
  { baseUrl, token, canLoad, savedId }: { baseUrl: string; token: string; canLoad: boolean; savedId?: string },
) {
  const [environmentId, setEnvironmentId] = useState(savedId ?? "");
  const active = useRef<AbortController | null>(null);

  const load = useCallback(() => {
    if (!canLoad) return;
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    mutate({ token, baseUrl, signal: controller.signal }, {
      onSuccess: (items) => {
        if (controller.signal.aborted) return;
        setEnvironmentId((id) => items.some((item) => item.id === id) ? id :
          items.length === 1 ? items[0]!.id : "");
      },
    });
  }, [canLoad, token, baseUrl, mutate]);

  useEffect(() => {
    reset();
    if (savedId === undefined) setEnvironmentId("");
    if (!canLoad) return;
    const timer = setTimeout(load, token ? 600 : 0);
    return () => {
      clearTimeout(timer);
      active.current?.abort();
    };
  }, [canLoad, savedId, token, load, reset]);

  return { environmentId, setEnvironmentId, load,
    environmentValid: !!environmentId && data?.some((item) => item.id === environmentId) === true };
}
