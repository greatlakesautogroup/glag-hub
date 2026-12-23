import type { Directory, Placement } from "../api/access.ts";
import { destination, providers, stores, type Provider } from "../api/provisioning.ts";
import { ProviderMark } from "./ProviderMark.tsx";

export function Destination({ directory, provider, selection, select, current }: {
  directory: Directory; provider: Provider; selection?: Placement; select: (value?: Placement) => void; current?: string | null;
}) {
  const options = stores(directory).filter(({ placement }) => placement && destination(provider, placement) &&
    destination(provider, placement) !== current);
  if (!options.length) return (
    <div className="setup-note">No eligible stores. <a href="#/locations">Set up store mappings in Locations</a>.</div>
  );
  return (
    <div className="destination">
      <label>Store
        <select required value={selection?.dealershipId ?? ""} onChange={event =>
          select(options.find(item => item.id === event.target.value)?.placement)}>
          <option value="" disabled>Choose a store</option>
          {options.map(store => <option value={store.id} key={store.id}>{store.label}</option>)}
        </select>
      </label>
      <div className="destination-detail" aria-live="polite">
        <ProviderMark provider={provider} />
        <div>{providers[provider].location}<strong>{selection ? destination(provider, selection) : "Choose a store to see the destination"}</strong></div>
      </div>
    </div>
  );
}
