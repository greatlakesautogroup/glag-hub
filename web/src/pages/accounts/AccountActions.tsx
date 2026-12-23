import { useState, type FormEvent } from "react";
import { DeleteOutlined, InboxOutlined, SwapOutlined, UndoOutlined } from "@ant-design/icons";
import { Alert, Button, Modal } from "antd";
import type { Directory, Placement, Session } from "../../api/access.ts";
import type { Action } from "../../api/actions.ts";
import type { Account, User } from "../../api/directory.ts";
import { changeAccount, writeFailure, type Change, type Operation, type Submission } from "../../api/provisioning.ts";
import { Destination } from "../../components/Destination.tsx";
import { DialogForm } from "../../components/DialogForm.tsx";
import { ProviderMark } from "../../components/ProviderMark.tsx";

const operations = {
  archive: { label: "Archive", title: "Archive Google user", icon: <InboxOutlined aria-hidden="true" />, permission: "hub.google.archive",
    detail: "Google keeps the account data and blocks sign-in. This ends Hub sessions for this Google account. Check Archived User licensing before continuing." },
  unarchive: { label: "Unarchive", title: "Unarchive Google user", icon: <UndoOutlined aria-hidden="true" />, permission: "hub.google.unarchive",
    detail: "Google restores the previous status, which can be suspended. Have a matching license available and assign it after unarchiving." },
  move: { label: "Change OU", title: "Move Google user", icon: <SwapOutlined aria-hidden="true" />, permission: "hub.google.move",
    detail: "The new organizational unit can change Workspace policies. Hub grants stay the same." },
  delete: { label: "Delete", title: "Delete Entra user", icon: <DeleteOutlined aria-hidden="true" />, permission: "hub.entra.delete",
    detail: "Microsoft moves the user to Deleted users for 30 days. The Hub keeps the account history. Google accounts and Hub grants stay in place." },
} as const;

type AccountContext = {
  directory: Directory; actions: Action[]; session: Session;
  user: User; account: Account; refresh: (notice?: Change) => void;
};

export function AccountActions({ account, user, actions, session, directory, refresh }: AccountContext) {
  const [kind, setKind] = useState<Change>();
  if (account.missingSince || !account.lastSeenAt || account.state === "unobserved") return null;
  const possible: Change[] = account.provider === "entra" ? ["delete"] :
    account.state === "archived" ? ["unarchive"] : user.id === session.actorId ? ["move"] : ["move", "archive"];
  const available = possible.filter(key => actions.includes(operations[key].permission));
  if (!available.length) return null;
  return (
    <>
      {available.map(key => <Button key={key} danger={key === "delete"} icon={operations[key].icon}
        aria-label={operations[key].title} onClick={() => setKind(key)}>{operations[key].label}</Button>)}
      {kind && <ChangeDialog {...{ kind, account, user, session, directory, refresh }} close={() => setKind(undefined)} />}
    </>
  );
}

function ChangeDialog({ kind, account, user, session, directory, refresh, close }: Omit<AccountContext, "actions"> & {
  kind: Change; close: () => void;
}) {
  const [placement, setPlacement] = useState<Placement>();
  const [confirmed, setConfirmed] = useState("");
  const [state, setState] = useState<Submission>({ kind: "ready" });
  const pending = state.kind === "pending";
  const dialog = operations[kind];
  const address = account.provider === "google" ? account.email : account.upn;
  const blocked = directory.domains === null || state.kind === "unknown" || state.kind === "stale" || (kind === "delete" && confirmed !== address) || (kind === "move" && !placement);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || blocked) return;
    let operation: Operation;
    if (kind === "delete" && account.provider === "entra") operation = { kind, account, confirmedUpn: confirmed };
    else if (kind === "move" && account.provider === "google" && placement) operation = { kind, account, placement };
    else if ((kind === "archive" || kind === "unarchive") && account.provider === "google") operation = { kind, account };
    else return;
    setState({ kind: "pending" });
    try {
      await changeAccount(session, user, operation);
      if (!session.signal.aborted) refresh(kind);
    } catch (error) {
      if (!session.signal.aborted) setState(writeFailure(error));
    }
  }

  return (
    <Modal open centered title={dialog.title} footer={null} closable={!pending} onCancel={() => { if (!pending) close(); }}>
      <DialogForm pending={pending} onSubmit={submit} onCancel={close} disabled={blocked} danger={kind === "delete"} submitLabel={dialog.title}>
        <div className="confirm-target">
          <ProviderMark provider={account.provider} />
          <div><strong>{account.displayName}</strong>{address}{account.location && <span>{account.location}</span>}</div>
        </div>
        <p>{dialog.detail}</p>
        {kind === "move" && <Destination directory={directory} provider="google" selection={placement} select={setPlacement} current={account.location} />}
        {kind === "delete" && <label>Type the user principal name to confirm
          <input required value={confirmed} onChange={e => setConfirmed(e.target.value)} autoCapitalize="none" spellCheck={false} />
        </label>}
        {directory.domains === null && <div className="setup-note">Enable directory sync and complete an import before changing accounts.</div>}
        {"message" in state && <Alert type="error" role="alert" showIcon title={state.message} />}
        {state.kind === "stale" && <Button onClick={() => refresh()}>Refresh accounts</Button>}
      </DialogForm>
    </Modal>
  );
}
