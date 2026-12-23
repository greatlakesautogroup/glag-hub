import { memo } from "react";
import { RightOutlined, SafetyCertificateOutlined } from "@ant-design/icons";
import { initials } from "../../format.ts";
import { scopeOptions, type Directory } from "../../api/access.ts";
import type { User } from "../../api/directory.ts";
import { scopeValue } from "../../api/grants.ts";
import { ProviderMark } from "../../components/ProviderMark.tsx";
import type { stores } from "../../api/provisioning.ts";

type Props = { directory: Directory; locations: ReturnType<typeof stores>; users: User[] };

export const UserTable = memo(function UserTable({ directory, locations, users }: Props) {
  const { roles, actorId } = directory;
  const labels = new Map(roles.map(role => [role.code, role.label]));
  const scopes = new Map(scopeOptions(directory).map(option => [option.value, option.label]));
  const byStore = new Map(locations.map(item => [item.id, item.label]));
  return (
    <table className="users" aria-label="Users">
      <thead><tr>
        <th>User</th><th>Accounts</th><th>Store</th><th>Role &amp; scope</th><th><span className="visually-hidden">Actions</span></th>
      </tr></thead>
      <tbody>
        {users.map(({ id, name, email, principal, grants, googleCount, entraCount, statuses, missingCount, needsReview, storeIds }) => (
          <tr key={id}>
            <td>
              <a className="person" aria-keyshortcuts="ArrowUp ArrowDown" title={`View accounts for ${name}`} href={`#/users/${id}/accounts`} aria-label={`Accounts for ${name}`}>
                <span className="initials" aria-hidden="true">{initials(name)}</span>
                <div>
                  <strong>{name}</strong>{id === actorId && <span className="you">You</span>}
                  <span className="email">{email ?? principal ?? "No email"}</span>
                </div>
                <RightOutlined aria-hidden="true" />
              </a>
            </td>
            <td><div className="providers">
              {googleCount > 0 && <span><ProviderMark provider="google" />Google{googleCount > 1 && ` ×${googleCount}`}</span>}
              {entraCount > 0 && <span><ProviderMark provider="entra" />Entra{entraCount > 1 && ` ×${entraCount}`}</span>}
              {googleCount + entraCount === 0 && "No accounts"}
              {statuses.map(({ state, count }) => (
                <span key={state} className={state === "archived" ? state : "attention"}>
                  {count > 1 ? count + " " + state : state[0].toUpperCase() + state.slice(1)}
                </span>
              ))}
              {needsReview && <span className="attention">{missingCount ? `${missingCount} missing` : "Needs review"}</span>}
            </div></td>
            <td className="store-cell">
              {storeIds.map(store => <span key={store}>{byStore.get(store) ?? "Unknown store"}</span>)}
              {!storeIds.length && <span className="unmapped">Unmapped</span>}
            </td>
            <td>
              <div className="roles">
                {grants.map(grant => <div key={grant.role + scopeValue(grant.scope)}>
                  <strong>{labels.get(grant.role)}</strong>
                  <span>{scopes.get(scopeValue(grant.scope))}</span>
                </div>)}
                {!grants.length && "No roles"}
              </div>
            </td>
            <td>
              <a className="permission-link" href={`#/users/${id}/permissions`} aria-label={`Permissions for ${name}`}>
                <SafetyCertificateOutlined aria-hidden="true" />Permissions
              </a>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
});
