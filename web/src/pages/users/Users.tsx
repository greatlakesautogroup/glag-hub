import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { FilterOutlined, SearchOutlined } from "@ant-design/icons";
import { Button, Input, type InputRef } from "antd";
import { accessPath, accessRequest, type Session } from "../../api/access.ts";
import { useDirectoryRead, type DirectoryProps } from "../../hooks/useDirectoryRead.ts";
import type { Action } from "../../api/actions.ts";
import { loadUsers, pageSize, queryLimit, type UserFilters } from "../../api/directory.ts";
import { stores } from "../../api/provisioning.ts";
import { GroupedOptions } from "../../components/GroupedOptions.tsx";
import { Pagination } from "../../components/Pagination.tsx";
import { Retry } from "../../components/Retry.tsx";
import { DirectorySync } from "./DirectorySync.tsx";
import { UserTable } from "./UserTable.tsx";
import { CreateUser } from "./CreateUser.tsx";

const searchDelay = 150;

export function Users({ directory, setDirectory, session, actions, filter, setFilter }: DirectoryProps & {
  actions: Action[];
  filter: UserFilters; setFilter: (filter: UserFilters) => void;
}) {
  const { roles } = directory;
  const load = useCallback((active: Session) => loadUsers(active, filter), [filter]);
  const { result, reload } = useDirectoryRead(session, load);
  const afterSync = useCallback(() => {
    accessRequest(session, accessPath).then(catalog => {
      if (!session.signal.aborted) setDirectory(current => current === directory ? catalog : current);
    }, reload);
  }, [session, setDirectory, directory, reload]);
  const page = typeof result === "object" ? result.data : undefined;
  const locations = useMemo(() => stores(directory), [directory]);
  const search = useRef<InputRef>(null);
  const [expanded, setExpanded] = useState(false);
  const [query, setQuery] = useState(filter.q ?? "");
  const size = filter.size ?? pageSize;
  const searching = (filter.q ?? "") !== query;
  const refinements = [filter.role, filter.provider, filter.state, filter.store, filter.review].filter(Boolean).length;
  const filtered = !!(refinements || query.trim());

  useEffect(() => {
    const focus = (event: KeyboardEvent) => {
      if (event.key !== "/" || event.ctrlKey || event.metaKey || event.altKey || document.querySelector('[role="dialog"]') ||
          document.activeElement?.matches("input, textarea, select, [contenteditable]")) return;
      event.preventDefault();
      search.current?.focus({ cursor: "all" });
    };
    window.addEventListener("keydown", focus);
    return () => window.removeEventListener("keydown", focus);
  }, []);

  useEffect(() => {
    if (!searching) return;
    const timer = window.setTimeout(() => setFilter({ ...filter, q: query, page: 1 }), query ? searchDelay : 0);
    return () => clearTimeout(timer);
  }, [query, filter, searching, setFilter]);

  useLayoutEffect(() => {
    if (page && !page.items.length && page.page > 1) {
      setFilter({ ...filter, page: Math.max(1, Math.ceil(page.total / size)) });
    }
  }, [page, filter, setFilter, size]);

  function change(next: Partial<UserFilters>) {
    setFilter({ ...filter, q: query, ...next, page: 1 });
  }

  function clear() {
    setQuery("");
    setFilter({ page: 1, size });
    search.current?.focus();
  }

  return (
    <section className="directory">
      <div className="page-title">
        <h1>Users {page && <span className="count" aria-live="polite">{page.total.toLocaleString()}</span>}</h1>
        <CreateUser {...{ directory, actions, session, reload, setDirectory }} />
      </div>
      {actions.includes("hub.directory.sync") && <DirectorySync session={session} onSuccess={afterSync} />}
      <div className="panel user-panel" onKeyDown={event => {
        if (searching || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing) return;
        if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
        const entries = Array.from(event.currentTarget.querySelectorAll<HTMLElement>('[aria-keyshortcuts="/"], .person'));
        const current = entries.findIndex(entry => entry === event.target);
        if (current < 0) return;
        const next = entries[current + (event.key === "ArrowDown" ? 1 : -1)];
        if (!next) return;
        event.preventDefault();
        next.focus();
      }}>
        <div className="filters" data-expanded={expanded}>
          <Input ref={search} prefix={<SearchOutlined aria-hidden="true" />} allowClear aria-label="Filter by name or email"
            placeholder="Search users" title="Search by name, email, UPN, alias or location" aria-keyshortcuts="/" suffix={!query && <kbd>/</kbd>} autoComplete="off" spellCheck={false}
            maxLength={queryLimit} value={query} onChange={event => setQuery(event.target.value)}
            onKeyDown={event => {
              if (event.key === "Escape" && !event.nativeEvent.isComposing) setQuery("");
            }} onPressEnter={() => change({})} />
          <Button className="toggle-filters" icon={<FilterOutlined aria-hidden="true" />} aria-label="Filters" aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}>Filters{refinements > 0 && ` (${refinements})`}</Button>
          <select aria-label="Filter by store" value={filter.store ?? ""} onChange={event => change({ store: event.target.value })}>
            <option value="">All stores</option>
            {locations.filter(store => store.placement?.googlePath || store.placement?.entraOffice).map(store =>
              <option key={store.id} value={store.id}>{store.label}</option>)}
          </select>
          <select aria-label="Filter by provider" value={filter.provider ?? ""}
            onChange={event => change({ provider: event.target.value })}>
            <option value="">All providers</option>
            <option value="google">Google</option>
            <option value="entra">Entra</option>
            <option value="both">Both providers</option>
          </select>
          <select aria-label="Filter by account status" value={filter.state ?? ""}
            onChange={event => change({ state: event.target.value })}>
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="archived">Archived</option>
            <option value="suspended">Suspended</option>
            <option value="disabled">Disabled</option>
            <option value="missing">Missing</option>
            <option value="unobserved">Unobserved</option>
          </select>
          <select aria-label="Filter by role" value={filter.role ?? ""}
            onChange={event => change({ role: event.target.value })}>
            <option value="">All roles</option>
            <GroupedOptions options={roles.map(role => ({
              value: `role:${role.code}`, label: role.label, group: role.department,
            }))} />
            <option value="none">No roles</option>
          </select>
          <label className="review-filter">
            <input type="checkbox" checked={!!filter.review} onChange={event => change({ review: event.target.checked })} />
            Needs review
          </label>
        </div>
        {filtered && <div className="filter-result">
          <span role="status">{typeof result !== "string" && (page && !searching ?
            `${page.total.toLocaleString()} matching ${page.total === 1 ? "user" : "users"}` : "Filtering…")}</span>
          <Button type="link" onClick={clear}>Clear filters</Button>
        </div>}
        {!result && <div className="empty" role="status">Loading users…</div>}
        {typeof result === "string" && (
          <Retry message="Couldn’t load users." onRetry={reload} />
        )}
        {page && page.total > 0 && <UserTable users={page.items} directory={directory} locations={locations} />}
        {page?.total === 0 && <div className="empty" role="status">
          <SearchOutlined aria-hidden="true" />
          <strong>{filtered ? "No matching users" : "No users yet"}</strong>
          <span>{filtered ? "Try a different search or clear the filters." : "New users appear here after directory sync."}</span>
        </div>}
        {page && !searching && page.total > 0 && <Pagination page={page.page} total={page.total} size={size}
          resize={size => change({ size })} onChange={next => {
            setFilter({ ...filter, page: next });
            window.scrollTo(0, 0);
          }} />}
      </div>
    </section>
  );
}
