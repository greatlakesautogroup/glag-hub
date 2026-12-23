import { useCallback, useLayoutEffect, useState, type Dispatch, type SetStateAction } from "react";
import type { Directory, Session } from "../api/access.ts";

export type DirectoryProps = {
  directory: Directory; setDirectory: Dispatch<SetStateAction<Directory>>; session: Session;
};

type Result<T> = "failed" | "missing" | { data: T; session: Session };

export function useDirectoryRead<T>(session: Session, load: (session: Session) => Promise<T>) {
  const [generation, setGeneration] = useState(0);
  const reload = useCallback(() => setGeneration(value => value + 1), []);
  const [response, setResponse] = useState<{
    session: Session; load: typeof load; generation: number; result: Result<T>;
  }>();

  useLayoutEffect(() => {
    const controller = new AbortController();
    const signal = AbortSignal.any([session.signal, controller.signal]);
    const pending = { ...session, signal };
    const finish = (result: Result<T>) => {
      if (!signal.aborted) setResponse({ session, load, generation, result });
    };
    load(pending).then(data => finish({ data, session: pending }),
      error => finish(error instanceof Error && error.message === "not_found" ? "missing" : "failed"));
    return () => controller.abort();
  }, [session, load, generation]);

  const result = response?.session === session && response.load === load && response.generation === generation
    ? response.result : undefined;
  return { result, reload };
}
