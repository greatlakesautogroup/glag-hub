import { useState, type FormEvent } from "react";
import { ArrowRightOutlined, CheckCircleFilled, UserAddOutlined } from "@ant-design/icons";
import { Alert, Button, Modal } from "antd";
import { accessPath, accessRequest, type Placement } from "../../api/access.ts";
import type { DirectoryProps } from "../../hooks/useDirectoryRead.ts";
import type { Action } from "../../api/actions.ts";
import type { UserId } from "../../api/directory.ts";
import { createAccount, providers, writeFailure, type Provider, type Submission } from "../../api/provisioning.ts";
import { Destination } from "../../components/Destination.tsx";
import { DialogForm } from "../../components/DialogForm.tsx";
import { ProviderMark } from "../../components/ProviderMark.tsx";

export function CreateUser({ directory, setDirectory, session, actions, reload }: DirectoryProps & { actions: Action[]; reload: () => void }) {
  const choices: Provider[] = ["google", "entra"];
  const allowed = choices.filter(provider => actions.includes(providers[provider].create));
  const [selected, select] = useState<Provider>();
  const [state, setState] = useState<Submission | { kind: "created"; id: UserId; address: string }>({ kind: "ready" });
  const [placement, setPlacement] = useState<Placement>();
  const [username, setUsername] = useState("");
  const [selectedDomain, setDomain] = useState("");
  const provider = selected ?? allowed[0];
  if (!provider) return null;
  const domains = directory.domains?.filter(item => item.provider === provider).map(item => item.name) ?? [];
  const domain = domains.length === 1 ? domains[0] : domains.find(item => item === selectedDomain) ?? "";
  const addressLabel = provider === "google" ? "Primary email" : "User principal name";
  const pending = state.kind === "pending";

  function choose(next?: Provider) {
    if (pending) return;
    setPlacement(undefined);
    setDomain("");
    setState({ kind: "ready" });
    select(next);
    if (!next) setUsername("");
  }

  async function refreshStores() {
    setPlacement(undefined);
    setDomain("");
    setState({ kind: "pending" });
    try {
      const catalog = await accessRequest(session, accessPath);
      if (session.signal.aborted) return;
      setDirectory(catalog);
      setState({ kind: "ready" });
    } catch {
      if (!session.signal.aborted) setState({ kind: "stale", message: "Couldn’t refresh stores. Try again." });
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!placement || !domain || pending || state.kind === "unknown" || state.kind === "stale") return;
    const data = new FormData(event.currentTarget);
    setState({ kind: "pending" });
    try {
      const created = await createAccount(session, placement, {
        provider, domain, username, givenName: String(data.get("givenName")).trim(),
        familyName: String(data.get("familyName")).trim(), password: String(data.get("password")),
      });
      if (session.signal.aborted) return;
      setState({ kind: "created", address: username + "@" + domain, id: created.userId });
      reload();
    } catch (error) {
      if (!session.signal.aborted) setState(writeFailure(error));
    }
  }

  return (
    <>
      <Button type="primary" icon={<UserAddOutlined aria-hidden="true" />}
        onClick={() => choose(allowed.find(p => directory.domains?.some(item => item.provider === p)) ?? allowed[0])}>
        Create user
      </Button>
      <Modal open={!!selected} title={state.kind === "created" ? "User created" : "Create user"} width={548}
        footer={null} closable={!pending} onCancel={() => choose()} destroyOnHidden centered>
        {state.kind === "created" ? <div className="dialog-form">
          <div className="success-line"><CheckCircleFilled aria-hidden="true" />{state.address}</div>
          <p>The new Hub user has no grants. Review matching accounts before assigning access.</p>
          <div className="form-actions">
            <Button onClick={() => choose()}>Done</Button>
            <Button type="primary" href={`#/users/${state.id}/accounts`}>Open accounts <ArrowRightOutlined aria-hidden="true" /></Button>
          </div>
        </div> : <DialogForm pending={pending} onSubmit={submit} onCancel={() => choose()}
          disabled={!domain || !placement || state.kind === "unknown" || state.kind === "stale"} submitLabel={`Create ${providers[provider].name} user`}>
          <div className="provider-choices" role="group" aria-label="Provider">
            {allowed.map(key => <button key={key} type="button" aria-pressed={provider === key}
              onClick={() => { if (provider !== key) choose(key); }}>
              <ProviderMark provider={key} />{providers[key].title}
            </button>)}
          </div>
          {!domains.length ? <div className="setup-note">
            {directory.domains === null ? <>
              <strong>Sync the directory first</strong>
              <p>Enable directory sync and complete an import before creating users.</p>
            </> : <>
              <strong>No {providers[provider].name} domain found</strong>
              <p>Sync an active {provider === "google" ? "Google user with a primary email" : "Entra member with a user principal name"} in the domain you need.</p>
            </>}
            <a href="#/locations">Set up store mappings in Locations</a>
          </div> : <>
            <div className="form-pair">
              <label>First name<input required name="givenName" maxLength={100} pattern=".*\S.*" /></label>
              <label>Last name<input required name="familyName" maxLength={100} pattern=".*\S.*" /></label>
            </div>
            <div className={domains.length > 1 ? "form-pair address-fields" : undefined}>
              <label>{domains.length > 1 ? "Username" : addressLabel}
                <span className="username"><input aria-label="Username" placeholder="first.last" required autoCapitalize="none"
                  spellCheck={false} maxLength={64} value={username} onChange={e => setUsername(e.target.value.toLowerCase())}
                  pattern="[a-z0-9]+([._\-][a-z0-9]+)*" title="Use letters and digits separated by periods, underscores or hyphens." />
                  {domains.length === 1 && <span>@{domain}</span>}</span>
              </label>
              {domains.length > 1 && <>
                <label>Domain
                  <select required value={domain} onChange={event => setDomain(event.target.value)}>
                    <option value="" disabled>Choose a domain</option>
                    {domains.map(name => <option key={name} value={name}>@{name}</option>)}
                  </select>
                </label>
                <small aria-live="polite">{addressLabel} · {domain ? (username || "first.last") + "@" + domain : "Choose a domain"}</small>
              </>}
            </div>
            <Destination directory={directory} provider={provider} selection={placement} select={setPlacement} />
            <label>Temporary password
              <input key={provider} type="password" name="password" autoComplete="new-password" required minLength={12}
                maxLength={100} pattern="[!-~]{12,100}" aria-describedby="password-help" />
              <small id="password-help">12–100 ASCII characters, no spaces. Change required at first sign-in.</small>
            </label>
          </>}
          {"message" in state && <Alert type="error" role="alert" showIcon title={state.message} />}
          {state.kind === "stale" && <Button onClick={refreshStores}>Refresh stores</Button>}
        </DialogForm>}
      </Modal>
    </>
  );
}
