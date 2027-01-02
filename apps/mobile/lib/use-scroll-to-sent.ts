import { useCallback, useEffect, useMemo, useRef, type RefObject } from "react";
import type { FlashListRef } from "@shopify/flash-list";
import { rowKey } from "./row-keys";
import { useOnSent } from "./use-on-sent";

const FOLLOW_MS = 3000;

export function useScrollToSent<T>(
  listRef: RefObject<FlashListRef<T> | null>,
  rows: readonly (readonly string[])[] | null,
  onSent: () => void,
) {
  const target = useRef<{ key: string; until: number } | null>(null);
  const rowsRef = useRef(rows);
  const reveal = useCallback(
    (animated: boolean) => {
      const current = target.current;
      const list = rowsRef.current;
      if (!current || !list) return;
      if (Date.now() > current.until) {
        target.current = null;
        return;
      }
      const index = list.findIndex((ids) =>
        ids.some((id) => rowKey(id) === current.key),
      );
      if (index < 0) return;
      if (list[index].includes(current.key)) {
        current.until = Infinity;
      } else if (current.until === Infinity) {
        current.until = Date.now() + FOLLOW_MS;
      }
      if (index === list.length - 1) {
        void listRef.current?.scrollToEnd({ animated });
      } else {
        void listRef.current?.scrollToIndex({
          index,
          animated,
          viewPosition: 1,
        });
      }
    },
    [listRef],
  );

  useEffect(() => {
    rowsRef.current = rows;
    reveal(false);
  }, [rows, reveal]);

  const ids = useMemo(() => rows?.flat() ?? null, [rows]);
  const start = useCallback(
    (id: string) => {
      target.current = { key: rowKey(id), until: Infinity };
      onSent();
      reveal(true);
    },
    [onSent, reveal],
  );
  useOnSent(ids, start);

  const follow = useCallback(() => reveal(false), [reveal]);
  const release = useCallback(() => {
    target.current = null;
  }, []);

  return { follow, release };
}
