import type { Provider } from "../api/provisioning.ts";

export function ProviderMark({ provider }: { provider: Provider }) {
  return provider === "google" ? <img className="provider-mark" src="/google.svg" alt="" /> :
    <span className="provider-mark microsoft" aria-hidden="true" />;
}
