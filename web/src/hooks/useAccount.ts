import { useCallback, useEffect, useRef, useState } from "react";
import { loadAccount, loginNotice, logout, type Account } from "../api/account.ts";

type Session = Account | { status: "refresh"; message?: string };
const checking = { status: "checking" } as const;

export function useAccount() {
  const [session, setSession] = useState<Session>(() => ({
    status: "refresh",
    message: loginNotice(location.search),
  }));
  const channel = useRef<BroadcastChannel | null>(null);

  const reset = useCallback((next: Session) => {
    setSession(current => {
      if (current.status === "signingOut" || current.status === "logoutFailed") return current;
      return next;
    });
  }, []);

  const complete = useCallback((next: Session) => {
    setSession(current => current === session ? next : current);
  }, [session]);

  const retry = useCallback(() => reset({ status: "refresh" }), [reset]);
  const expire = useCallback(() => {
    reset({ status: "guest", message: "Your session ended. Sign in again to continue." });
  }, [reset]);

  useEffect(() => {
    if (location.search) history.replaceState(null, "", "/");
    const hide = () => reset(checking);
    const restore = (event: PageTransitionEvent) => { if (event.persisted) retry(); };
    if ("BroadcastChannel" in window) {
      channel.current = new BroadcastChannel("glag-session");
      channel.current.onmessage = retry;
    }
    const events = new AbortController();
    const options = { signal: events.signal };
    window.addEventListener("online", retry, options);
    window.addEventListener("offline", retry, options);
    window.addEventListener("pagehide", hide, options);
    window.addEventListener("pageshow", restore, options);
    return () => {
      events.abort();
      channel.current?.close();
    };
  }, [reset, retry]);

  useEffect(() => {
    if (session.status === "signingOut" || session.status === "logoutFailed") return;
    let pending: AbortController | undefined;

    function check() {
      pending?.abort();
      if (!navigator.onLine) return complete({ status: "offline" });
      const request = new AbortController();
      pending = request;
      const message = session.status === "refresh" ? session.message : undefined;
      const finish = (result: Account) => {
        if (!request.signal.aborted) complete(result);
      };
      loadAccount(request.signal, message).then(finish, () => finish({ status: "unavailable" }));
    }

    const visibility = () => { if (!document.hidden) check(); };
    document.addEventListener("visibilitychange", visibility);
    if (session.status === "refresh") check();
    return () => {
      pending?.abort();
      document.removeEventListener("visibilitychange", visibility);
    };
  }, [session, complete]);

  useEffect(() => {
    if (session.status !== "signedIn") return;
    const expiresIn = Date.parse(session.profile.expiresAt) - Date.now();
    const timeout = window.setTimeout(expire, Math.max(0, expiresIn));
    return () => window.clearTimeout(timeout);
  }, [session, expire]);

  async function signOut() {
    setSession({ status: "signingOut" });
    try {
      await logout();
      channel.current?.postMessage("signed-out");
      setSession({ status: "guest", message: "You’re signed out. Google may still be signed in on this device." });
    } catch {
      setSession({ status: "logoutFailed" });
    }
  }

  const account = session.status === "refresh" ? checking : session;
  return { account, retry, signOut, expire };
}
