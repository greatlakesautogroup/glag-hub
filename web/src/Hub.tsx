import { useLayoutEffect, useState } from "react";
import {
  CheckCircleFilled, DesktopOutlined, EnvironmentOutlined, ExportOutlined, LoadingOutlined, LogoutOutlined,
  MoonOutlined, ReloadOutlined, SafetyCertificateOutlined, SunOutlined, TeamOutlined, UserOutlined, WifiOutlined,
} from "@ant-design/icons";
import { Alert, Avatar, Button, ConfigProvider, Flex, Result, Segmented, Spin, Typography } from "antd";
import type { Appearance } from "./main.tsx";
import { displayDate, initials } from "./format.ts";
import type { Profile } from "./api/account.ts";
import { useAccount } from "./hooks/useAccount.ts";
import { Access } from "./pages/Access.tsx";
import { Brands, Dealerships } from "./Dealerships.tsx";

const { Text } = Typography;
const modes = [
  { value: "system", title: "Use device theme", icon: <DesktopOutlined aria-hidden="true" /> },
  { value: "light", title: "Light mode", icon: <SunOutlined aria-hidden="true" /> },
  { value: "dark", title: "Dark mode", icon: <MoonOutlined aria-hidden="true" /> },
] as const;

type Props = { mode: Appearance; setMode: (mode: Appearance) => void };

const profilePage = { href: "#/profile", label: "Profile", icon: <UserOutlined aria-hidden="true" /> } as const;
const directoryPages = [
  { href: "#/users", label: "Users", icon: <TeamOutlined aria-hidden="true" /> },
  { href: "#/locations", label: "Locations", icon: <EnvironmentOutlined aria-hidden="true" /> },
] as const;

export function Hub({ mode, setMode }: Props) {
  const { account, signOut, retry, expire } = useAccount();
  const profile = account.status === "signedIn" ? account.profile : undefined;
  const actions = profile?.actions.global ?? [];
  const pages = actions.includes("hub.access.view") ? [profilePage, ...directoryPages] : [profilePage];
  const session = profile && `${profile.id}/${profile.signedInAt}`;
  const [owner, setOwner] = useState(session);
  const [hash, setHash] = useState(location.hash);
  if (owner !== session) {
    setOwner(session);
    if (owner) setHash("");
  }

  const detail = /^#\/users\/([^/]+)\/(permissions|accounts)$/.exec(hash);
  const userId = detail?.[1].toLowerCase();
  const accounts = detail?.[2] === "accounts";
  const page = pages.find(item => item.href === (userId ? "#/users" : hash)) ?? profilePage;
  const path = page === profilePage ? profilePage.href : hash;

  useLayoutEffect(() => {
    const navigate = () => setHash(location.hash);
    window.addEventListener("hashchange", navigate);
    return () => window.removeEventListener("hashchange", navigate);
  }, []);

  useLayoutEffect(() => {
    if (!session && account.status === "checking") return;
    if (location.hash && (!session || location.hash !== path)) {
      history.replaceState(null, "", session ? path : "/");
      setHash(location.hash);
    }
    window.scrollTo(0, 0);
    const title = userId && page.href === "#/users" ? (accounts ? "Accounts" : "Permissions") : page.label;
    document.title = session ? `${title} · Great Lakes` : "Great Lakes Auto Group";
  }, [session, account.status, hash, page, path, userId, accounts]);

  if (account.status === "checking" || account.status === "signingOut") {
    return <main className="hub waiting"><Connection status={account.status} retry={retry} signOut={signOut} /></main>;
  }

  return (
    <div className={profile ? "hub account" : "hub access"}>
      <header>
        <div className="topbar">
          <span className="wordmark">
            <img src="/great-lakes.jpg" alt="Great Lakes Auto Group" />
          </span>
          {profile && pages.length > 1 && (
            <nav aria-label="Main">
              {pages.map(item => (
                <a key={item.href} href={item.href} aria-current={page === item ? "page" : undefined}>
                  {item.icon}{item.label}
                </a>
              ))}
            </nav>
          )}
          <Segmented<Appearance>
            aria-label="Appearance"
            size={profile ? "middle" : "large"}
            value={mode}
            onChange={setMode}
            options={modes.map(({ value, title, icon }) => ({
              value, title, label: <>{icon}<span className="visually-hidden">{title}</span></>,
            }))}
          />
          {profile && <button className="sign-out" aria-label="Sign out" title="Sign out" onClick={signOut}>
            <LogoutOutlined aria-hidden="true" /><span>Sign out</span>
          </button>}
        </div>
      </header>
      {account.status === "signedIn" ? (
        <main className="workspace">
          <ConfigProvider wave={{ disabled: true }} button={{ loadingIcon: <LoadingOutlined aria-hidden="true" /> }}>
            {page.href === "#/profile" ? <MyProfile profile={account.profile} /> :
              <Access key={session} actorId={account.profile.id} signedInAt={account.profile.signedInAt}
                actions={actions} refresh={retry} expire={expire}
                page={page.href} userId={userId} accounts={accounts} />}
          </ConfigProvider>
        </main>
      ) : (
        <main className="entry">
          {account.status === "guest" ? <SignIn message={account.message} /> :
            <Connection status={account.status} retry={retry} signOut={signOut} />}
        </main>
      )}
      {account.status === "guest" && <><Brands /><Dealerships /></>}
    </div>
  );
}

function SignIn({ message }: { message?: string }) {
  return (
    <section className="signin">
      <h1>Employee sign-in</h1>
      <p className="intro">Use your <strong>@egreatlakes.com</strong> email.</p>
      {message && <Alert showIcon type="info" title={message} />}
      <a className="google" href="/api/auth/google">
        <img src="/google.svg" width={20} height={20} alt="" />
        Sign in with Google
      </a>
    </section>
  );
}

function MyProfile({ profile }: { profile: Profile }) {
  return (
    <section className="profile">
      <div className="profile-banner">
        <div className="identity">
          <Avatar className="portrait" size={72} src={profile.picture || undefined} alt={profile.name}>
            {initials(profile.name)}
          </Avatar>
          <div>
            <span className="profile-label">My profile</span>
            <h1>{profile.name}</h1>
            <Text copyable={{ text: profile.email }}>{profile.email}</Text>
          </div>
        </div>
      </div>
      <div className="details">
        <section className="panel">
          <h2><img width={20} height={20} alt="" src="/google.svg" />Google Account</h2>
          <dl>
            <dt>Workspace</dt><dd>{profile.domain}</dd>
            <dt>Email</dt><dd className="verified"><CheckCircleFilled aria-hidden="true" /> Verified</dd>
          </dl>
          <a href="https://myaccount.google.com/" target="_blank" rel="noopener noreferrer">
            Manage Google Account <ExportOutlined aria-hidden="true" />
          </a>
        </section>
        <section className="panel">
          <h2><SafetyCertificateOutlined aria-hidden="true" />Account access</h2>
          <dl>
            <dt>First sign-in</dt><dd>{displayDate(profile.joinedAt, false)}</dd>
            <dt>Signed in</dt><dd>{displayDate(profile.signedInAt)}</dd>
            <dt>Session ends</dt><dd>{displayDate(profile.expiresAt)}</dd>
          </dl>
        </section>
      </div>
    </section>
  );
}

const reconnect = {
  subTitle: "Connect to the internet to check your session and view your profile.",
  button: "Try again",
  action: "retry",
} as const;

const connection = {
  checking: "Checking your session…",
  signingOut: "Signing out…",
  offline: { ...reconnect, title: "You’re offline", icon: <WifiOutlined aria-hidden="true" /> },
  unavailable: { ...reconnect, title: "Can’t connect to the server" },
  logoutFailed: {
    title: "Sign-out incomplete",
    subTitle: "Your session may still be active. Reconnect and sign out before leaving this device.",
    button: "Retry sign out",
    action: "signOut",
  },
} as const;

function Connection({ status, ...actions }: {
  status: keyof typeof connection; retry: () => void; signOut: () => void;
}) {
  const view = connection[status];
  if (typeof view === "string") {
    return (
      <Flex role="status" align="center" gap={12}>
        <Spin /><Text>{view}</Text>
      </Flex>
    );
  }
  const { action, button, ...warning } = view;
  return (
    <Result
      status="warning"
      {...warning}
      extra={<Button type="primary" size="large" icon={<ReloadOutlined aria-hidden="true" />} onClick={actions[action]}>
        {button}
      </Button>}
    />
  );
}
