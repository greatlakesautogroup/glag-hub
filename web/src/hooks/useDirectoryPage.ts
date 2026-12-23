import { useCallback, useLayoutEffect, useState } from "react";
import type { Session } from "../api/access.ts";
import { pageSize, type Page } from "../api/directory.ts";
import { useDirectoryRead } from "./useDirectoryRead.ts";

export function useDirectoryPage<T>(session: Session, read: (session: Session, page: number) => Promise<Page<T>>) {
  const [number, setNumber] = useState(1);
  const load = useCallback((active: Session) => read(active, number), [read, number]);
  const { result, reload } = useDirectoryRead(session, load);
  const page = typeof result === "object" ? result.data : undefined;

  useLayoutEffect(() => {
    if (page && !page.items.length && page.page > 1) setNumber(Math.max(1, Math.ceil(page.total / pageSize)));
  }, [page]);

  return { result, page, reload, setNumber };
}
