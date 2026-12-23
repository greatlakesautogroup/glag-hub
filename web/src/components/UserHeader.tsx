import { ArrowLeftOutlined, SafetyCertificateOutlined, TeamOutlined } from "@ant-design/icons";
import { initials } from "../format.ts";
import type { User } from "../api/directory.ts";

export function UserHeader({ user, page }: { user: User; page: "accounts" | "permissions" }) {
  return (
    <>
      <a className="back-link" href="#/users"><ArrowLeftOutlined aria-hidden="true" />Users</a>
      <div className="identity">
        <span className="initials" aria-hidden="true">{initials(user.name)}</span>
        <div><h1>{user.name}</h1><span className="email">{user.email ?? user.principal ?? "No email"}</span></div>
      </div>
      <div className="detail-links" role="navigation" aria-label="User details">
        <a href={`#/users/${user.id}/accounts`} aria-current={page === "accounts" ? "page" : undefined}>
          <TeamOutlined aria-hidden="true" />Accounts <span>{user.googleCount + user.entraCount}</span>
        </a>
        <a href={`#/users/${user.id}/permissions`} aria-current={page === "permissions" ? "page" : undefined}>
          <SafetyCertificateOutlined aria-hidden="true" />Permissions <span>{user.grants.length}</span>
        </a>
      </div>
    </>
  );
}
