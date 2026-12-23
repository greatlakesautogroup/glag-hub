import { useState, type FormEvent, type ReactNode } from "react";
import { EditOutlined, EnvironmentOutlined, PlusOutlined, SearchOutlined, ShopOutlined } from "@ant-design/icons";
import { Alert, Button, Input, Modal } from "antd";
import type { Action } from "../../api/actions.ts";
import { accessRequest, registered, type Placement } from "../../api/access.ts";
import type { DirectoryProps } from "../../hooks/useDirectoryRead.ts";
import { DialogForm } from "../../components/DialogForm.tsx";
import { Mapping } from "./Mapping.tsx";
import { stores } from "../../api/provisioning.ts";
import { ProviderMark } from "../../components/ProviderMark.tsx";
import { queryLimit } from "../../api/directory.ts";

export function Locations({ directory, setDirectory, session, actions }: DirectoryProps & { actions: Action[] }) {
  const [saved, setSaved] = useState("");
  const { rooftops, dealerships } = directory;
  const [query, setQuery] = useState("");
  const [editing, setEditing] = useState<string>();
  const places = stores(directory);
  const selected = places.find(place => place.id === editing);
  const search = query.trim().toLowerCase();
  const filtered = places.filter(place =>
    [place.label, place.placement?.googlePath, place.placement?.entraOffice].some(value => value?.toLowerCase().includes(search)));
  const byRooftop = new Map<string, typeof places>();
  for (const store of filtered) {
    byRooftop.set(store.rooftopId, [...byRooftop.get(store.rooftopId) ?? [], store]);
  }
  const sites = rooftops.map(site => ({ ...site, stores: byRooftop.get(site.id) ?? [] }))
    .filter(site => site.stores.length || site.name.toLowerCase().includes(search));
  const manage = actions.includes("hub.placements.manage");

  function mapped(placement: Placement) {
    setDirectory(current => ({
      ...current, placements: [...current.placements.filter(row => row.dealershipId !== placement.dealershipId), placement],
    }));
    setEditing(undefined);
    setSaved("Store mapping saved for " + selected?.name);
  }

  async function registerRooftop(data: FormData) {
    const site = await accessRequest(session, "/api/rooftops", { name: String(data.get("name")) });
    setDirectory(current => ({ ...current, rooftops: registered(current.rooftops, site) }));
    setSaved("Registered " + site.name);
  }

  async function registerDealership(data: FormData) {
    const store = await accessRequest(session, "/api/dealerships", {
      rooftopId: String(data.get("rooftopId")), name: String(data.get("name")),
    });
    setDirectory(current => ({ ...current, dealerships: registered(current.dealerships, store) }));
    setSaved("Registered " + store.name);
  }

  return (
    <section className="locations">
      <div className="page-title">
        <div><h1>Locations</h1>
          <p>{rooftops.length} {rooftops.length === 1 ? "rooftop" : "rooftops"} · {dealerships.length} {dealerships.length === 1 ? "dealership" : "dealerships"}</p>
        </div>
        <div className="registration">
          {actions.includes("hub.rooftops.create") && <Registration kind="rooftop" register={registerRooftop} />}
          {actions.includes("hub.dealerships.create") && (
            <Registration kind="dealership" register={registerDealership} disabled={!rooftops.length}>
              <label>
                Parent rooftop
                <select name="rooftopId" required defaultValue="">
                  <option value="" disabled>Select a rooftop</option>
                  {rooftops.map(({ id, name }) => <option value={id} key={id}>{name}</option>)}
                </select>
              </label>
            </Registration>
          )}
        </div>
      </div>
      {saved && <Alert type="success" showIcon role="status" title={saved} />}
      <div className="location-tools">
        <Input prefix={<SearchOutlined aria-hidden="true" />} allowClear aria-label="Search locations" placeholder="Search locations"
          maxLength={queryLimit} value={query} onChange={event => setQuery(event.target.value)} />
        {manage && <p>Map each dealership to the Google unit and Entra office used for new accounts.</p>}
      </div>
      {!sites.length && <div className="empty panel">{search ? "No matching locations" : "No rooftops registered"}</div>}
      {sites.map(({ id, name, stores }) => (
        <section key={id} className="panel site">
          <h2><EnvironmentOutlined aria-hidden="true" />{name}<span className="count">{stores.length}</span></h2>
          <ul>
            {stores.map(store => <li key={store.id}>
              <strong><ShopOutlined aria-hidden="true" />{store.name}</strong>
              {(manage || store.placement) && <dl>
                <div><dt><ProviderMark provider="google" />Google organizational unit</dt><dd>{store.placement?.googlePath || "Not mapped"}</dd></div>
                <div><dt><ProviderMark provider="entra" />Entra office</dt><dd>{store.placement?.entraOffice || "Not mapped"}</dd></div>
              </dl>}
              {manage && <Button icon={<EditOutlined aria-hidden="true" />} onClick={() => setEditing(store.id)}
                aria-label={`Map store ${store.label}`}>{store.placement ? "Edit mapping" : "Map store"}</Button>}
            </li>)}
            {!stores.length && <li>No dealerships</li>}
          </ul>
        </section>
      ))}
      {selected && manage && <Mapping key={selected.placement?.revision ?? 0} store={selected} session={session} setDirectory={setDirectory}
        save={mapped} close={() => setEditing(undefined)} />}
    </section>
  );
}

function Registration({ kind, register, disabled, children }: {
  kind: "rooftop" | "dealership";
  register: (data: FormData) => Promise<void>;
  disabled?: boolean;
  children?: ReactNode;
}) {
  const [state, setState] = useState<"closed" | "open" | "pending" | "failed">("closed");
  const pending = state === "pending";
  const title = `Register ${kind}`;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setState("pending");
    try {
      await register(new FormData(event.currentTarget));
      setState("closed");
    } catch {
      setState("failed");
    }
  }

  return (
    <>
      <Button icon={<PlusOutlined aria-hidden="true" />} disabled={disabled} onClick={() => setState("open")}>
        Add {kind}
      </Button>
      <Modal centered open={state !== "closed"} title={title} footer={null} destroyOnHidden
        onCancel={() => { if (!pending) setState("closed"); }}>
        <DialogForm pending={pending} onSubmit={submit} onCancel={() => setState("closed")} submitLabel={title}>
          {children}
          <label>
            {kind === "rooftop" ? "Rooftop name" : "Dealership name"}
            <input required maxLength={100} name="name" />
          </label>
          {state === "failed" && <Alert type="error" title="Couldn’t register. Check the name and try again." />}
        </DialogForm>
      </Modal>
    </>
  );
}
