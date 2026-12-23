import type { Account } from "../../api/directory.ts";
import { ProviderMark } from "../../components/ProviderMark.tsx";
import { providers } from "../../api/provisioning.ts";

export function AccountIdentity({ account }: { account: Account }) {
  return (
    <div className="account-identity">
      <div className="providers">
        <strong><ProviderMark provider={account.provider} />{providers[account.provider].title}</strong>
        {account.provider === "entra" && <span>{account.userType}</span>}
        {!account.missingSince && <span className={`status ${account.state}`}>{account.state[0].toUpperCase() + account.state.slice(1)}</span>}
        {account.missingSince && <span className="attention">Missing</span>}
      </div>
      <h3>{account.displayName}</h3>
      <span className="email">{account.provider === "google" ? account.email : account.email ?? account.upn}</span>
      {account.provider === "entra" && account.email && account.email !== account.upn &&
        <span className="email">UPN {account.upn}</span>}
    </div>
  );
}
