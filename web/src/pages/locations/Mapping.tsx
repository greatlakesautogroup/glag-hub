import { useRef, useState, type FormEvent } from "react";
import { ArrowLeftOutlined, SearchOutlined, ShopOutlined } from "@ant-design/icons";
import { Alert, Button, Modal } from "antd";
import { accessPath, accessRequest, type Placement } from "../../api/access.ts";
import { useDirectoryRead, type DirectoryProps } from "../../hooks/useDirectoryRead.ts";
import { placementOptions, savePlacement, stores, writeFailure } from "../../api/provisioning.ts";
import { queryLimit } from "../../api/directory.ts";
import { DialogForm } from "../../components/DialogForm.tsx";
import { ProviderMark } from "../../components/ProviderMark.tsx";

export function Mapping({ store, session, setDirectory, save, close }: Omit<DirectoryProps, "directory"> & {
  store: ReturnType<typeof stores>[number]; save: (value: Placement) => void; close: () => void;
}) {
  const [state, setState] = useState<"ready" | "pending" | ReturnType<typeof writeFailure>>("ready");
  const [verified, setVerified] = useState(false);
  const [values, setValues] = useState({
    googlePath: store.placement?.googlePath ?? "", entraOffice: store.placement?.entraOffice ?? "",
  });
  const [comparing, setComparing] = useState(false);
  const [query, setQuery] = useState("");
  const compare = useRef<HTMLButtonElement>(null);
  const blocked = typeof state === "object" && state.kind !== "refused";
  const { result } = useDirectoryRead(session, placementOptions);
  const options = typeof result === "object" ? result.data : undefined;
  const pending = state === "pending";
  const pairs = options?.pairs ?? [];
  const search = query.trim().toLowerCase();
  const matches = pairs.filter(pair => [pair.googlePath, pair.entraOffice].some(value => value.toLowerCase().includes(search)));

  function edit(googlePath: string, entraOffice: string) {
    setValues({ googlePath, entraOffice });
    setVerified(false);
  }

  async function refresh() {
    setState("pending");
    try {
      const catalog = await accessRequest(session, accessPath);
      if (session.signal.aborted) return;
      const placement = catalog.placements.find(item => item.dealershipId === store.id);
      setDirectory(catalog);
      edit(placement?.googlePath ?? "", placement?.entraOffice ?? "");
      setState("ready");
    } catch {
      if (!session.signal.aborted) setState({ kind: "stale", message: "Couldn’t refresh the mapping. Try again." });
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || comparing || blocked || !verified) return;
    setState("pending");
    try {
      const placement = await savePlacement(session, {
        dealershipId: store.id, revision: store.placement?.revision ?? 0,
        googlePath: values.googlePath.trim(), entraOffice: values.entraOffice.trim(),
      });
      if (!session.signal.aborted) save(placement);
    } catch (error) {
      if (session.signal.aborted) return;
      const reason = writeFailure(error);
      setState(reason.kind === "unknown" ? { kind: "unknown", message: "Couldn’t confirm the save. Refresh to check the current mapping." } : reason);
    }
  }

  return (
    <Modal open centered title={comparing ? "Compare linked accounts" : "Store mapping"} footer={null} closable={!pending} onCancel={() => { if (!pending) close(); }}>
      <DialogForm pending={pending} onSubmit={submit} onCancel={close} disabled={blocked} submitLabel={comparing ? null : "Save mapping"}>
        <strong className="store-heading"><ShopOutlined aria-hidden="true" />{store.label}</strong>
        {!comparing && <p>Use the exact values from the provider. Leave a field blank to block new accounts for that provider.</p>}
        {pairs.length > 0 && <div className="pair-picker">
          <button type="button" className="compare" ref={compare} onClick={() => {
            setComparing(!comparing);
            setQuery("");
          }}>
            {comparing ? <><ArrowLeftOutlined aria-hidden="true" /> Back to mapping</> :
              <><SearchOutlined aria-hidden="true" /> Compare linked accounts</>}
          </button>
          {comparing && <>
            <p>Choose a pair to fill both fields. Check it against the store before saving.</p>
            <input type="search" placeholder="Search units and offices" aria-label="Search units and offices"
              value={query} onChange={e => setQuery(e.target.value)} maxLength={queryLimit}
              onKeyDown={e => { if (e.key === "Enter") e.preventDefault(); }} />
            <div className="observed-pairs">
              {matches.map(({ googlePath, entraOffice, users }) => <button type="button" key={googlePath + "\0" + entraOffice}
                onClick={() => {
                  edit(googlePath, entraOffice);
                  setComparing(false);
                  compare.current?.focus();
                }}>
                <ProviderMark provider="google" /><span>{googlePath}</span>
                <ProviderMark provider="entra" /><span>{entraOffice}</span>
                <small>{users.toLocaleString()} linked {users === 1 ? "user" : "users"}</small>
              </button>)}
              {!matches.length && <span role="status">No matching pairs</span>}
            </div>
          </>}
        </div>}
        {!comparing && <>
          <label>Google organizational unit
            <input name="googlePath" value={values.googlePath} onChange={event => edit(event.target.value, values.entraOffice)}
              list="google-units" placeholder="/Stores/Dealership" pattern="(/[^\/]+)+" maxLength={1024}
              title="Enter a full path below the root unit." />
          </label>
          <datalist id="google-units">{options?.google.map(path => <option key={path} value={path} />)}</datalist>
          <label>Entra office location
            <input name="entraOffice" value={values.entraOffice} onChange={event => edit(values.googlePath, event.target.value)}
              list="entra-offices" maxLength={128} placeholder="Office name" />
            <small>Sets officeLocation. Group and administrative unit membership stay unchanged.</small>
          </label>
          <datalist id="entra-offices">{options?.entra.map(office => <option key={office} value={office} />)}</datalist>
          {typeof result === "string" && <p>Couldn’t load suggestions. Enter values from your directory.</p>}
          <label className="check-line"><input type="checkbox" required checked={verified} onChange={event => setVerified(event.target.checked)} />I verified these destinations for {store.label}.</label>
          {typeof state === "object" && <Alert type="error" role="alert" title={state.message} />}
          {blocked && <Button onClick={refresh}>Refresh mapping</Button>}
        </>}
      </DialogForm>
    </Modal>
  );
}
