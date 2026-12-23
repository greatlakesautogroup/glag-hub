import { useCallback, useMemo, useState } from "react";
import { MissingUser, Retry } from "../components/Retry.tsx";
import { useDirectoryRead, type DirectoryProps } from "../hooks/useDirectoryRead.ts";
import { accessPath, accessRequest, type Directory, type Session } from "../api/access.ts";
import type { Action } from "../api/actions.ts";
import { isUserId, loadUser, type UserFilters, type UserId } from "../api/directory.ts";
import { Accounts } from "./accounts/Accounts.tsx";
import { Locations } from "./locations/Locations.tsx";
import { Permissions } from "./Permissions.tsx";
import { Users } from "./users/Users.tsx";

type Route = { page: "#/users" | "#/locations"; userId?: string; accounts: boolean; actions: Action[] };

function catalog(session: Session) {
  return accessRequest(session, accessPath);
}

export function Access({ actorId, signedInAt, refresh, expire, ...route }: Route & Pick<Session, "actorId" | "signedInAt" | "refresh" | "expire">) {
  const session = useMemo(() => ({
    actorId, signedInAt, refresh, expire, signal: new AbortController().signal,
  }), [actorId, signedInAt, refresh, expire]);
  const { result, reload } = useDirectoryRead(session, catalog);
  if (typeof result === "string") return <Retry message="Couldn’t load the directory." onRetry={reload} />;
  if (!result) return (
    <div role="status" className="placeholder">
      <span className="visually-hidden">Loading directory…</span>
      <div className="panel" />
    </div>
  );
  return <DirectoryPanel initial={result.data} session={result.session} {...route} />;
}

function DirectoryPanel({ initial, session: actor, page, actions, userId, accounts }: Route & {
  initial: Directory; session: Session;
}) {
  const [directory, setDirectory] = useState(initial);
  const [filter, setFilter] = useState<UserFilters>({ page: 1 });
  const session = useMemo(() => ({ ...actor, catalog: directory }), [actor, directory]);
  const data = { directory, setDirectory, session, actions };

  if (page === "#/locations") return <Locations key={actions.join("/")} {...data} />;
  if (!userId) return <Users key={actions.join("/")} {...data} filter={filter} setFilter={setFilter} />;
  if (!isUserId(userId)) return <MissingUser />;
  return <UserPage key={`${userId}/${accounts}/${actions.join("/")}`} {...data} id={userId} accounts={accounts} />;
}

function UserPage({ id, accounts, actions, ...data }: DirectoryProps & { id: UserId; accounts: boolean; actions: Action[] }) {
  const [initial] = useState(data.session);
  const load = useCallback((session: Session) => loadUser(session, id), [id]);
  const { result, reload } = useDirectoryRead(initial, load);
  if (result === "missing") return <MissingUser />;
  if (result === "failed") return <Retry message="Couldn’t load this user." onRetry={reload} />;
  if (!result) return <div className="empty" role="status">Loading user…</div>;
  if (accounts) return <Accounts {...data} session={result.session} actions={actions} detail={result.data} reload={reload} />;
  return <Permissions {...data} session={result.session} user={result.data.user} editable={actions.includes("hub.grants.replace")} />;
}
