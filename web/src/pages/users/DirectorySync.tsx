import { useLayoutEffect, useState } from "react";
import { CloudSyncOutlined, DownOutlined, SyncOutlined } from "@ant-design/icons";
import { Button } from "antd";
import { displayDate } from "../../format.ts";
import type { Session } from "../../api/access.ts";
import { advanced, loadSync, startSync, type SyncStatus } from "../../api/directorySync.ts";

const pollInterval = 5_000;
const pollLimit = 12 * 60_000;
const modes = { enabled: "Enabled", disabled: "Disabled", configuration: "Configuration required" };
const failures = {
  configuration: "Check the directory configuration.",
  google: "Google Workspace could not be read.",
  entra: "Microsoft Entra could not be read.",
  invalid_data: "The directory returned invalid data.",
  limit: "The directory exceeded an import limit.",
  timeout: "The run timed out.",
  database: "The database could not save the update.",
  shutdown: "The server stopped during the run.",
};

type View =
  | { phase: "check"; status?: SyncStatus; notice?: string }
  | { phase: "idle"; status: SyncStatus; notice?: string }
  | { phase: "submit"; status: SyncStatus }
  | { phase: "poll"; status: SyncStatus; deadline: number; notice?: string }
  | { phase: "failed"; status?: SyncStatus; notice: string };

export function DirectorySync({ session, onSuccess }: { session: Session; onSuccess: () => void }) {
  const [view, setView] = useState<View>({ phase: "check" });
  const { status } = view;
  const [expanded, setExpanded] = useState(false);

  useLayoutEffect(() => {
    if (view.phase === "idle" || view.phase === "failed") return;
    const controller = new AbortController();
    const signal = AbortSignal.any([session.signal, controller.signal]);
    const active = { ...session, signal };

    if (view.phase === "submit") {
      startSync(active).then(run => {
        if (!signal.aborted) setView({
          phase: "poll", status: { ...view.status, current: run }, deadline: Date.now() + pollLimit,
        });
      }, error => {
        if (signal.aborted) return;
        const notice = error instanceof Error && error.message === "sync_busy" ? "A sync is already in progress."
          : error instanceof Error && error.message === "sync_unavailable" ? "Sync is unavailable."
          : "Couldn’t confirm the sync request.";
        setView({ phase: "check", status, notice });
      });
      return () => controller.abort();
    }

    const read = () => loadSync(active).then(next => {
      if (signal.aborted) return;
      if (status && advanced(next.lastSuccessAt, status.lastSuccessAt)) onSuccess();
      const notice = view.phase === "check" ? view.notice : undefined;
      if (!next.current) return setView({ phase: "idle", status: next, notice });
      const deadline = view.phase === "poll" ? view.deadline : Date.now() + pollLimit;
      setView({ phase: "poll", status: next, deadline, notice });
    }, () => {
      if (!signal.aborted) setView({ phase: "failed", status, notice: "Couldn’t refresh sync status." });
    });

    if (view.phase === "check") {
      read();
      return () => controller.abort();
    }
    const stop = window.setTimeout(() => {
      controller.abort();
      setView({ phase: "failed", status, notice: "Status checks paused after 12 minutes." });
    }, Math.max(0, view.deadline - Date.now()));
    const poll = window.setTimeout(read, pollInterval);
    return () => {
      controller.abort();
      window.clearTimeout(poll);
      window.clearTimeout(stop);
    };
  }, [session, view, status, onSuccess]);

  const latest = status?.latest;
  const counts = latest?.counts;
  const state = status?.current?.state;
  const warning = status?.usableRoots === 0 || latest?.errorCode || ("notice" in view && view.notice);
  const show = expanded || !!warning;
  return (
    <section className="directory-sync" aria-label="Directory sync">
      <div className="sync-heading">
        <h2><button type="button" aria-expanded={show} onClick={() => setExpanded(!expanded)} disabled={!!warning}>
          <CloudSyncOutlined aria-hidden="true" />Directory sync <DownOutlined aria-hidden="true" />
        </button></h2>
        <span role="status" className={status?.mode === "enabled" && !warning ? "online" : ""}>
          {status ? modes[status.mode] : view.phase === "check" && "Checking…"}
          {state && (state === "queued" ? " · Queued" : " · Running")}
        </span>
        {status && <div className="last-success"><span>Last success</span> {status.lastSuccessAt ? displayDate(status.lastSuccessAt) : "Never"}</div>}
      </div>
      {show && <div className="sync-details">
        {status && <dl className="membership">
          <div><dt>Usable Roots</dt><dd>{status.usableRoots}</dd></div>
          {latest && <div><dt>Last finished</dt><dd>{displayDate(latest.finishedAt)}</dd></div>}
          {status.nextDueAt && <div><dt>Next sync</dt><dd>{displayDate(status.nextDueAt)}</dd></div>}
        </dl>}
        {counts && <dl className="sync-counts" aria-label="Latest sync counts">
          <div><dt>Google</dt><dd>{counts.google}</dd></div>
          <div><dt>Entra</dt><dd>{counts.entra}</dd></div>
          <div><dt>New users</dt><dd>{counts.usersCreated}</dd></div>
          <div><dt>Auto-linked</dt><dd>{counts.autoLinked}</dd></div>
          <div><dt>Newly missing</dt><dd>{counts.newlyMissing}</dd></div>
          <div><dt>Needs review</dt><dd>{counts.reviewUsers}</dd></div>
        </dl>}
        {latest?.errorCode && <div className="attention">Last sync failed. {failures[latest.errorCode]}</div>}
        {status?.usableRoots === 0 && <div role="alert" className="attention">No usable Root accounts remain.</div>}
        {"notice" in view && view.notice && <div role="alert" className="attention">{view.notice}</div>}
      </div>}
      {view.phase === "failed"
        ? <Button onClick={() => setView({ phase: "check", status })}>Check status</Button>
        : <Button icon={<SyncOutlined aria-hidden="true" spin={state === "running"} />}
            disabled={view.phase !== "idle" || status?.mode !== "enabled"}
            loading={view.phase === "submit"}
            onClick={() => {
              setExpanded(true);
              if (status) setView({ phase: "submit", status });
            }}>Sync now</Button>}
    </section>
  );
}
