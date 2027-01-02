import { useEffect, useRef } from "react";
import { newlySent } from "./sent-rows";

export function useOnSent(
  ids: readonly string[] | null,
  onSent: (id: string) => void,
) {
  const seen = useRef<Set<string> | null>(null);

  useEffect(() => {
    if (!ids) return;
    const sent = seen.current ? newlySent(seen.current, ids) : null;
    seen.current = new Set(ids);
    if (sent) onSent(sent);
  }, [ids, onSent]);
}
