import { useLayoutEffect, useRef, useState } from "react";
import { DeleteOutlined, PlusOutlined, InfoCircleOutlined, SafetyCertificateOutlined } from "@ant-design/icons";
import { Alert, Button, type AlertProps } from "antd";
import { GroupedOptions, type GroupedOption } from "../components/GroupedOptions.tsx";
import { UserHeader } from "../components/UserHeader.tsx";
import type { Action } from "../api/actions.ts";
import { accessPath, accessRequest, scopeOptions } from "../api/access.ts";
import type { DirectoryProps } from "../hooks/useDirectoryRead.ts";
import { loadUser, type User } from "../api/directory.ts";
import { hasDuplicateGrant, isGrant, scopeValue, type Scope } from "../api/grants.ts";

type ScopeOption = ReturnType<typeof scopeOptions>[number];
type DraftGrant = { role: string; scope?: Scope };
type RoleOption = GroupedOption & { scopes: ScopeOption[]; actions: string[] };
type Reload = { status: "reloading"; conflict?: "last_root" | "stale_grants" | "stale_accounts" };
const messages = {
  saved: { type: "success", title: "Grants saved." },
  failed: { type: "error", title: "Couldn’t save grants. Check the grants and try again." },
  stale_grants: { type: "warning", title: "Someone else changed these grants. Review the latest grants below." },
  stale_accounts: { type: "warning", title: "Linked accounts changed. Review the latest access below." },
  last_root: { type: "warning", title: "The Hub needs at least one Root. Grant Root to another user with a verified Google account first." },
  reloadFailed: { type: "error", title: "Couldn’t reload the latest grants." },
} satisfies Record<string, AlertProps>;

export function Permissions({ directory, setDirectory, session, user: initial, editable }: DirectoryProps & {
  user: User; editable: boolean;
}) {
  const [user, setUser] = useState(initial);
  const feedback = useRef<HTMLDivElement>(null);
  const [draft, setDraft] = useState<Pick<User, "revision" | "accountRevision"> & { grants: DraftGrant[] }>();
  const [result, setResult] = useState<"saving" | Reload | keyof typeof messages>();
  const { grants, revision, accountRevision } = draft ?? user;
  const ready = grants.filter(isGrant);
  const duplicate = hasDuplicateGrant(ready);
  const pending = result === "saving" || typeof result === "object";
  const scopes = scopeOptions(directory);
  const roles = directory.roles.map(role => ({
    value: role.code, label: role.label, group: role.department, actions: role.actions,
    scopes: scopes.filter(option => role.scopes.includes(option.scope.kind)),
  })).filter(role => role.scopes.length > 0);

  function edit(next: DraftGrant[] | undefined) {
    setDraft(next && { grants: next, revision, accountRevision });
    setResult(undefined);
  }

  useLayoutEffect(() => {
    if (typeof result !== "object") return;
    const controller = new AbortController();
    const signal = AbortSignal.any([session.signal, controller.signal]);
    accessRequest({ ...session, signal }, accessPath).then(async catalog => {
      const updated = await loadUser({ ...session, signal, catalog }, user.id);
      if (signal.aborted) return;
      setDirectory(catalog);
      setUser(updated.user);
      setResult(result.conflict);
    }).catch(() => {
      if (!signal.aborted) setResult("reloadFailed");
    });
    return () => controller.abort();
  }, [result, session, user.id, setDirectory]);

  useLayoutEffect(() => {
    if (result && !pending) feedback.current?.scrollIntoView({ block: "nearest" });
  }, [pending, result]);

  async function save() {
    setResult("saving");
    try {
      const saved = await accessRequest({ ...session, catalog: directory }, accessPath, {
        userId: user.id, revision, accountRevision, after: ready,
      });
      if (session.signal.aborted) return;
      if (user.id === session.actorId) return session.refresh();
      setUser(saved);
      setDraft(undefined);
      setResult("saved");
    } catch (error) {
      if (session.signal.aborted) return;
      if (error instanceof Error &&
          (error.message === "last_root" || error.message === "stale_grants" || error.message === "stale_accounts")) {
        setDraft(undefined);
        return setResult({ status: "reloading", conflict: error.message });
      }
      setResult("failed");
    }
  }

  return (
    <section className="permissions">
      <UserHeader user={user} page="permissions" />
      <section className="panel">
        <div className="panel-title">
          <div><h2>Role assignments</h2>
            <p>{editable ? "Choose a role and where it applies." : "You have read-only access to these grants."}</p>
          </div>
          {editable && <Button type="primary" icon={<PlusOutlined aria-hidden="true" />} disabled={!roles.length || pending || result === "reloadFailed"}
            onClick={() => edit([...grants, { role: "" }])}>Add grant</Button>}
        </div>
        {result && !pending && <div ref={feedback} role="status"><Alert showIcon {...messages[result]} /></div>}
        {result === "reloadFailed" ? <Button onClick={() => setResult({ status: "reloading" })}>Reload grants</Button> :
          <fieldset disabled={pending}>
            {!grants.length && <div className="empty"><SafetyCertificateOutlined aria-hidden="true" /><strong>No grants</strong>
              <span>This user has no assigned Hub permissions.</span>
            </div>}
            {grants.map((grant, index) => (
              <GrantRow
                key={index} grant={grant} number={index + 1} roles={roles}
                change={next => edit(grants.map(item => item === grant ? next : item))}
                remove={editable ? () => edit(grants.filter(item => item !== grant)) : undefined}
              />
            ))}
            {duplicate && <Alert type="warning" title="Use each role only once per scope." />}
            {editable && <div className="save">
              <span role="status">{draft ? "Unsaved changes" : "Up to date"}</span>
              {draft && <Button onClick={() => edit(undefined)}>Discard changes</Button>}
              <Button type="primary" loading={pending} disabled={!draft || duplicate || grants.length !== ready.length} onClick={save}>
                Save grants
              </Button>
            </div>}
          </fieldset>
        }
      </section>
      <section className="panel grant-guide">
        <h2><InfoCircleOutlined aria-hidden="true" />Scope guide</h2>
        <dl>
          <div><dt>Global</dt><dd>The whole Hub, including administration.</dd></div>
          <div><dt>Corporate</dt><dd>All rooftops and dealerships.</dd></div>
          <div><dt>Rooftop</dt><dd>One site and its dealerships.</dd></div>
          <div><dt>Dealership</dt><dd>One store at a single rooftop.</dd></div>
        </dl>
        <p>Scopes control Hub access. Store mappings in Locations control where new provider accounts go.</p>
      </section>
    </section>
  );
}

function GrantRow({ grant, number, roles, change, remove }: {
  grant: DraftGrant; number: number; roles: RoleOption[];
  change: (grant: DraftGrant) => void; remove?: () => void;
}) {
  const role = roles.find(option => option.value === grant.role);
  const scopes = role?.scopes ?? [];
  const selected = grant.scope ? scopeValue(grant.scope) : "";

  function chooseRole(role: RoleOption) {
    const matching = role.scopes.find(option => option.value === selected);
    const target = role.scopes.length === 1 ? role.scopes[0] : matching;
    change({ role: role.value, scope: target?.scope });
  }

  const scope = scopes.find(option => option.value === selected);
  if (!remove) return (
    <div className="assignment" role="group" aria-label={`Grant ${number}`}>
      <strong>{role?.label}</strong>
      <span>{scope?.label}</span>
      {role && <RoleSummary role={role} scope={scope} />}
    </div>
  );

  return (
    <div className="grant" role="group" aria-label={`Grant ${number}`}>
      <span className="grant-number" aria-hidden="true">{number}</span>
      <Choice label="Role" options={roles} value={grant.role} choose={chooseRole} />
      <Choice label="Scope" options={scopes} value={selected} disabled={scopes.length <= 1}
        choose={option => change({ role: grant.role, scope: option.scope })} />
      <Button type="text" aria-label="Remove grant" title="Remove grant" icon={<DeleteOutlined aria-hidden="true" />} onClick={remove} />
      {role && <RoleSummary role={role} scope={scope} />}
    </div>
  );
}

const permissionLabels: Record<Action, string> = {
  "hub.access.view": "View the directory",
  "hub.accounts.manage": "Review accounts",
  "hub.grants.replace": "Edit grants",
  "hub.directory.sync": "Run directory sync",
  "hub.dealerships.create": "Register dealerships",
  "hub.rooftops.create": "Register rooftops",
  "hub.placements.manage": "Manage store mappings",
  "hub.google.create": "Create Google users",
  "hub.google.archive": "Archive Google users",
  "hub.google.unarchive": "Unarchive Google users",
  "hub.google.move": "Move Google users",
  "hub.entra.create": "Create Entra users",
  "hub.entra.delete": "Delete Entra users",
};
const actionNames = new Map<string, string>(Object.entries(permissionLabels));

function RoleSummary({ role, scope }: { role: RoleOption; scope?: ScopeOption }) {
  return (
    <div className="grant-summary">
      {scope && <span>{scope.coverage}</span>}
      {role.actions.length ? <details>
        <summary>{role.actions.length} {role.actions.length === 1 ? "permission" : "permissions"}</summary>
        <ul>{role.actions.map(code => <li key={code}>{actionNames.get(code) ?? code}</li>)}</ul>
      </details> : <span>No Hub actions assigned to this role.</span>}
    </div>
  );
}

function Choice<T extends GroupedOption>({ label, options, value, choose, disabled }: {
  label: string; options: T[]; value: string; choose: (option: T) => void; disabled?: boolean;
}) {
  return (
    <label>
      {label}
      <select autoFocus={label === "Role" && !value} value={value} disabled={disabled} onChange={event => {
        const option = options.find(item => item.value === event.currentTarget.value);
        if (option) choose(option);
      }}>
        {!value && <option value="" disabled>Select a {label.toLowerCase()}</option>}
        <GroupedOptions options={options} />
      </select>
    </label>
  );
}
