import type { Session } from "./access.ts";
import { decode, oneOf, record, shape } from "./validation.ts";

export function request(path: string, { signal, ...options }: RequestInit = {}) {
  const timeout = AbortSignal.timeout(15_000);
  return fetch(path, {
    ...options,
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    cache: "no-store",
  });
}

const conflict = shape({
  error: oneOf("stale_accounts", "stale_grants", "last_root", "source_grants", "invalid_link", "sync_busy", "sync_unavailable",
    "placement_changed", "destination_taken", "domain_changed", "provider_denied", "provider_rejected", "duplicate_account",
    "protected_account", "unconfirmed"),
});

export const accessPath = "/api/access";

export async function sessionRequest({ actorId, signal, expire, refresh }: Session, path: string, body?: object): Promise<unknown> {
  signal.throwIfAborted();
  const response = await request(path, body ? {
    signal, method: path === accessPath ? "PUT" : "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ...body, expectedActorId: actorId }),
  } : { signal });
  signal.throwIfAborted();
  if (response.status === 401) expire();
  if (response.status === 403) refresh();
  if (response.status === 404) throw new Error("not_found");
  if (!response.ok && response.status !== 409) throw new Error("Directory request failed");
  const value: unknown = await response.json();
  signal.throwIfAborted();
  if (response.status === 409) throw new Error(decode(conflict, value).error);
  if (record(value) && "actorId" in value && value.actorId !== actorId) {
    refresh();
    throw new Error("Directory session changed");
  }
  return value;
}
