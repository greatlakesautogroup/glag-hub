import { useCallback, useState, type ReactNode } from "react";
import { Button, Input, Modal } from "antd";
import { scopeOptions, type Directory, type Session } from "../../api/access.ts";
import { useDirectoryPage } from "../../hooks/useDirectoryPage.ts";
import { displayDate } from "../../format.ts";
import { loadAccount } from "../../api/account.ts";
import {
  decideAccount, decisionFor, loadHistory, loadMatches, reasonLabels,
  type AccountEvent, type Proposal, type Selection,
} from "../../api/accountDecisions.ts";
import type { Action } from "../../api/actions.ts";
import { loadAccounts, loadUsers, queryLimit, type Account, type Page, type User } from "../../api/directory.ts";
import { scopeValue } from "../../api/grants.ts";
import { Pagination } from "../../components/Pagination.tsx";
import { AccountIdentity } from "./AccountIdentity.tsx";
import { confirmations } from "../../api/provisioning.ts";

export const reviewNotices = {
  ...confirmations,
  separated: "Accounts kept separate.",
  source_grants: "This user still has grants. Remove active grants in Permissions before linking. Restore inactive role scopes before removing their grants.",
  last_root: "The Hub needs at least one Root with a verified Google account.",
  stale_accounts: "Accounts or grants changed. Review the latest accounts before trying again.",
  invalid_link: "This account can no longer be moved. Review the latest accounts before trying again.",
  unknown: "Couldn’t confirm the decision. Check the latest accounts before trying again.",
};
export type ReviewNotice = keyof typeof reviewNotices;

type ReviewProps = {
  directory: Directory; session: Session; actions: Action[]; source: Selection;
  refresh: (notice?: ReviewNotice) => void;
};

export function AccountReview({ directory, session, actions, source, refresh }: ReviewProps) {
  const [view, setView] = useState<"Suggestions" | "Find account" | "History">("Suggestions");
  const [proposal, setProposal] = useState<Proposal>();
  const transfer = actions.includes("hub.grants.replace");
  const { account, user } = source;
  const matches = useCallback((active: Session, page: number) => loadMatches(active, account, page), [account]);
  const history = useCallback((active: Session, page: number) => loadHistory(active, account.id, page), [account.id]);

  function target(item: Selection, evidence?: ReactNode) {
    return (
      <div className="review-card" key={item.account.id}>
        <AccountIdentity account={item.account} />
        {evidence}
        <Owner label="Owner" user={item.user} directory={directory} />
        <div className="review-actions">
          {transfer && <Button type="primary" aria-label={`Link to ${item.account.displayName}`}
            onClick={() => setProposal({ kind: "link", source, target: item })}>Link</Button>}
          <Button aria-label={`Keep separate from ${item.account.displayName}`}
            onClick={() => setProposal({ kind: "separate", source, target: item })}>Keep separate</Button>
        </div>
      </div>
    );
  }

  return (
    <section className="account-review" aria-label={`Review for ${account.displayName}`}>
      <Owner label="Current owner" user={user} directory={directory} />
      <div className="review-actions review-tabs">
        <Button aria-pressed={view === "Suggestions"} onClick={() => setView("Suggestions")}>Suggestions</Button>
        <Button aria-pressed={view === "Find account"} onClick={() => setView("Find account")}>Find account</Button>
        <Button aria-pressed={view === "History"} onClick={() => setView("History")}>History</Button>
        {transfer && user.googleCount + user.entraCount > 1 &&
          <Button onClick={() => setProposal({ kind: "split", source })}>Split account</Button>}
      </div>
      {view === "Suggestions" && <ReviewList session={session} read={matches} empty="No suggestions">
        {item => target(item, <ul className="match-reasons">
          {item.reasons.map(reason => <li key={reason}>{reasonLabels[reason]}</li>)}
        </ul>)}
      </ReviewList>}
      {view === "Find account" && <AccountSearch session={session} source={user} target={target} />}
      {view === "History" && <ReviewList session={session} read={history} empty="No history">
        {item => <HistoryEntry key={item.id} item={item} account={account} />}
      </ReviewList>}
      {proposal && <Confirmation proposal={proposal} directory={directory} session={session}
        actions={actions} refresh={refresh} cancel={() => setProposal(undefined)} />}
    </section>
  );
}

function ReviewList<T>({ session, read, empty, children }: {
  session: Session; read: (session: Session, page: number) => Promise<Page<T>>;
  empty: string; children: (item: T) => ReactNode;
}) {
  const { result, page, reload, setNumber } = useDirectoryPage(session, read);

  if (!result) return <div role="status">Loading…</div>;
  if (!page) return <div role="alert">Couldn’t load results. <Button onClick={reload}>Try again</Button></div>;
  if (!page.total) return <div role="status">{empty}</div>;
  return (
    <>
      {page.items.map(item => children(item))}
      <Pagination page={page.page} total={page.total} onChange={setNumber} />
    </>
  );
}

function AccountSearch({ session, source, target }: {
  session: Session; source: User; target: (item: Selection) => ReactNode;
}) {
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<User>();
  const users = useCallback((active: Session, page: number) => loadUsers(active, { q: query, page }), [query]);
  return (
    <>
      <Input aria-label="Search users" placeholder="Name, email or UPN" autoComplete="off" allowClear
        maxLength={queryLimit} value={query} onChange={event => {
          setQuery(event.target.value);
          setSelected(undefined);
        }} />
      {selected && <Button onClick={() => setSelected(undefined)}>Back to matching users</Button>}
      {selected && <OwnerAccounts session={session} owner={selected} target={target} />}
      {!selected && query.trim() && <ReviewList key={query} session={session} read={users} empty="No matching users">
        {user => (
          <div className="review-card" key={user.id}>
            <strong>{user.name}</strong>
            <span>{user.email ?? "No email"}</span>
            {user.id === source.id ? "Current owner" : <Button aria-label={`Show accounts for ${user.name}`}
              onClick={() => setSelected(user)}>Show accounts</Button>}
          </div>
        )}
      </ReviewList>}
    </>
  );
}

function OwnerAccounts({ session, owner, target }: {
  session: Session; owner: User; target: (item: Selection) => ReactNode;
}) {
  const read = useCallback((active: Session, page: number) => loadAccounts(active, owner.id, page), [owner]);
  return <ReviewList session={session} read={read} empty="No accounts">
    {account => target({ account, user: owner })}
  </ReviewList>;
}

const eventNames = {
  discovered: "Discovered", autoLinked: "Linked automatically", linked: "Linked", split: "Split",
  separated: "Kept separate", missing: "Missing", returned: "Returned",
  created: "Account created", deleted: "Entra user deleted", moved: "Organizational unit changed",
  archived: "Google user archived", unarchived: "Google user unarchived",
};

function HistoryEntry({ item, account }: { item: AccountEvent; account: Account }) {
  return (
    <div className="review-card history-entry">
      <strong>{eventNames[item.kind]}</strong>
      <span>{item.actorName ? "By " + item.actorName : "Directory sync"} · <time dateTime={item.occurredAt}>{displayDate(item.occurredAt)}</time></span>
      <details>
        <summary>Event details</summary>
        {item.otherAccountId && <div>Other account {item.accountId === account.id ? item.otherAccountId : item.accountId}</div>}
        {item.fromUserId && <div>From user {item.fromUserId}</div>}
        {item.toUserId && <div>To user {item.toUserId}</div>}
        {item.actorId ? <div>Actor {item.actorId}</div> : <div>Import {item.runId}</div>}
      </details>
    </div>
  );
}

function Owner({ label, user, directory }: { label: string; user: User; directory: Directory }) {
  const scopes = scopeOptions(directory);
  return (
    <div className="review-owner">
      <span>{label}</span> <b>{user.name}</b>
      {!user.grants.length && <div>No grants</div>}
      {user.grants.map(({ role, scope }) => (
        <div key={role + scopeValue(scope)}>
          {directory.roles.find(item => item.code === role)?.label} · {scopes.find(item => item.value === scopeValue(scope))?.label}
        </div>
      ))}
    </div>
  );
}

const dialogs = {
  link: { title: "Link this account?", submit: "Confirm link" },
  split: { title: "Split this account?", submit: "Confirm split" },
  separate: { title: "Keep these accounts separate?", submit: "Confirm separation" },
};

async function verifySession(session: Session, actions: Action[]) {
  const current = await loadAccount(session.signal).catch(() => undefined);
  if (session.signal.aborted) return false;
  if (current?.status === "signedIn") {
    const { profile } = current;
    const global = profile.actions.global ?? [];
    if (profile.id === session.actorId && profile.signedInAt === session.signedInAt &&
        actions.length === global.length && actions.every(action => global.includes(action))) return true;
  }
  if (current?.status === "guest") session.expire();
  else session.refresh();
  return false;
}

function Confirmation({ proposal, directory, session, actions, refresh, cancel }: Omit<ReviewProps, "source"> & {
  proposal: Proposal; cancel: () => void;
}) {
  const [pending, setPending] = useState(false);
  const { source, kind } = proposal;
  const dialog = dialogs[kind];
  const movesGoogle = source.account.provider === "google" && kind !== "separate";

  async function confirm() {
    if (pending) return;
    setPending(true);
    try {
      const result = await decideAccount(session, decisionFor(proposal));
      if (session.signal.aborted) return;
      if (kind === "separate") return refresh("separated");
      if (movesGoogle && !await verifySession(session, actions)) return;
      location.hash = `#/users/${result.userId}/accounts`;
    } catch (error) {
      if (session.signal.aborted) return;
      const code = error instanceof Error ? error.message : "";
      if (code === "source_grants" || code === "last_root" || code === "invalid_link") return refresh(code);
      if (code === "stale_accounts" || code === "stale_grants" || code === "not_found") return refresh("stale_accounts");
      if (movesGoogle && !await verifySession(session, actions)) return;
      refresh("unknown");
    }
  }

  return (
    <Modal open centered title={dialog.title} footer={null} width={690} closable={!pending} onCancel={() => { if (!pending) cancel(); }}>
      <div className="review-confirm">
        <div className="review-pair">
          <div className="review-card">
            <AccountIdentity account={source.account} />
            <Owner label="Current owner" user={source.user} directory={directory} />
          </div>
          {kind !== "split" && <div className="review-card">
            <AccountIdentity account={proposal.target.account} />
            <Owner label={kind === "link" ? "Destination owner" : "Other owner"} user={proposal.target.user} directory={directory} />
          </div>}
        </div>
        {kind === "separate" ? <p>The owners and Google access stay the same. Future imports will stop suggesting this pair.</p> : (
          <>
            {kind === "link" && <p>Move {source.account.email ?? source.account.displayName} to the owner of {proposal.target.account.email ?? proposal.target.account.displayName}. Grants stay with their original users.
              {source.user.googleCount + source.user.entraCount === 1 && ` Linking the last account retires ${source.user.name}.`}</p>}
            {kind === "split" && <p>Create a user named {source.account.displayName}. The new user starts with no grants. Other accounts keep their access.</p>}
            {source.account.provider === "google" ? <p>This Google account will be signed out. At its next eligible sign-in it will use{" "}
              {kind === "link" ? `${proposal.target.user.name}’s grants.` : "the new user’s account with no grants."}</p> :
              <p>Entra accounts cannot sign in to the Hub. Google access stays the same.</p>}
          </>
        )}
        <div className="review-actions">
          <Button disabled={pending} onClick={() => refresh()}>Refresh accounts</Button>
          <Button disabled={pending} onClick={cancel}>Cancel</Button>
          <Button type="primary" loading={pending} onClick={confirm}>{dialog.submit}</Button>
        </div>
      </div>
    </Modal>
  );
}
