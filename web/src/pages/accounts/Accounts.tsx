import { useCallback, useMemo, useState } from "react";
import { ReloadOutlined } from "@ant-design/icons";
import { Alert, Button } from "antd";
import { displayDate } from "../../format.ts";
import { UserHeader } from "../../components/UserHeader.tsx";
import { AccountActions } from "./AccountActions.tsx";
import { destination, providers, stores } from "../../api/provisioning.ts";
import { useDirectoryRead, type DirectoryProps } from "../../hooks/useDirectoryRead.ts";
import { accessPath, accessRequest, type Session } from "../../api/access.ts";
import { AccountIdentity } from "./AccountIdentity.tsx";
import { AccountReview, reviewNotices, type ReviewNotice } from "./AccountReview.tsx";
import type { Action } from "../../api/actions.ts";
import { loadAccounts, loadUser, type AccountId, type UserDetail } from "../../api/directory.ts";
import { useDirectoryPage } from "../../hooks/useDirectoryPage.ts";
import { Pagination } from "../../components/Pagination.tsx";
import { MissingUser, Retry } from "../../components/Retry.tsx";

type Props = DirectoryProps & {
  detail: UserDetail; actions: Action[]; reload: () => void;
};

export function Accounts({ detail, session, directory, setDirectory, ...props }: Props) {
  const [update, setUpdate] = useState<{ notice?: ReviewNotice }>();
  const load = useCallback(async (active: Session) => {
    if (!update) return detail;
    const catalog = await accessRequest(active, accessPath);
    const latest = await loadUser({ ...active, catalog }, detail.user.id);
    if (!active.signal.aborted) setDirectory(catalog);
    return latest;
  }, [detail, update, setDirectory]);
  const { result, reload } = useDirectoryRead(session, load);
  const current = useMemo(() => ({ ...session, catalog: directory }), [session, directory]);
  if (!result) return <div className="empty" role="status">Loading accounts…</div>;
  if (result === "missing") return <MissingUser />;
  if (result === "failed") return <Retry message="Couldn’t reload this user." onRetry={reload} />;
  return <AccountList {...props} detail={result.data} directory={directory} session={current} notice={update?.notice}
    refresh={notice => setUpdate({ notice })} />;
}

function AccountList({ detail, session, directory, actions, reload, refresh, notice }: Omit<Props, "setDirectory"> & {
  notice?: ReviewNotice; refresh: (notice?: ReviewNotice) => void;
}) {
  const { user, createdAt, firstSignedInAt } = detail;
  const [selected, setSelected] = useState<AccountId>();
  const manage = actions.includes("hub.accounts.manage");
  const mapped = stores(directory).filter(store => user.storeIds.includes(store.id));
  const read = useCallback((active: Session, page: number) => loadAccounts(active, user.id, page), [user.id]);
  const { result, page, reload: retry, setNumber } = useDirectoryPage(session, read);

  return (
    <section className="accounts">
      <UserHeader user={user} page="accounts" />
      <section className="panel">
        <div className="panel-title">
          <dl className="membership">
            <div><dt>Created</dt><dd>{displayDate(createdAt, false)}</dd></div>
            <div><dt>First sign-in</dt><dd>{firstSignedInAt ? displayDate(firstSignedInAt) : "Never"}</dd></div>
          </dl>
          {manage && <Button icon={<ReloadOutlined aria-hidden="true" />} onClick={() => refresh()}>Refresh accounts</Button>}
        </div>
        {notice && <Alert role="alert" showIcon type={["separated", "archive", "delete", "move", "unarchive"].includes(notice) ? "success" : "warning"} title={reviewNotices[notice]} />}
        {!result && <div className="empty" role="status">Loading accounts…</div>}
        {typeof result === "string" && <Retry message="Couldn’t load accounts." onRetry={result === "missing" ? reload : retry} />}
        {page?.total === 0 && <div className="empty">No accounts</div>}
        {typeof result === "object" && result.data.items.map(account => (
          <section className="provider-account" key={account.id}>
            <AccountIdentity account={account} />
            <dl className="membership">
              {account.location && !account.missingSince && <div><dt>Store</dt>
                <dd>{mapped.find(store => store.placement && destination(account.provider, store.placement) === account.location)?.label ?? "Unmapped"}</dd>
              </div>}
              <div><dt>{providers[account.provider].location}</dt><dd>{account.location ?? "Not set"}</dd></div>
              <div><dt>Last seen</dt><dd>{account.lastSeenAt ? displayDate(account.lastSeenAt) : "Never"}</dd></div>
              {account.missingSince && <div><dt>Missing since</dt><dd>{displayDate(account.missingSince)}</dd></div>}
              {account.provider === "google" && <div><dt>Google login</dt><dd>{account.verifiedForLogin ? "Verified" : "Unavailable"}</dd></div>}
            </dl>
            <div className="account-actions">
              <AccountActions {...{ account, user, actions, session, directory, refresh }} />
              {manage && <Button aria-expanded={selected === account.id}
                aria-label={`${selected === account.id ? "Close review for" : "Review"} ${account.displayName}`}
                onClick={() => setSelected(selected === account.id ? undefined : account.id)}>
                {selected === account.id ? <span>Close<span className="review-label"> review</span></span> : "Review"}
              </Button>}
            </div>
            {manage && selected === account.id && <AccountReview session={result.session} directory={directory}
              actions={actions} source={{ user, account }} refresh={refresh} />}
          </section>
        ))}
        {page && <Pagination page={page.page} total={page.total} onChange={next => {
          setSelected(undefined);
          setNumber(next);
        }} />}
      </section>
    </section>
  );
}
