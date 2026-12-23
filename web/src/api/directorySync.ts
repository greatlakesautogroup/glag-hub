import type { Session } from "./access.ts";
import { decode, isCount, isTime, nullable, oneOf, shape, type Decoded } from "./validation.ts";
import { isRunId, isUserId } from "./directory.ts";
import { sessionRequest } from "./request.ts";

const path = "/api/directory-sync";
const empty = (value: unknown): value is null => value === null;
const counts = shape({
  google: isCount, entra: isCount, usersCreated: isCount, autoLinked: isCount,
  newlyMissing: isCount, reviewUsers: isCount,
});
const fields = { id: isRunId, trigger: oneOf("daily", "manual"), queuedAt: isTime };
const pending = { ...fields, finishedAt: empty, errorCode: empty, counts: empty };
const queued = shape({ ...pending, state: oneOf("queued"), startedAt: empty });
const running = shape({ ...pending, state: oneOf("running"), startedAt: isTime });
const succeeded = shape({
  ...fields, state: oneOf("succeeded"), startedAt: isTime, finishedAt: isTime, errorCode: empty, counts,
});
const failed = shape({
  ...fields, state: oneOf("failed"), startedAt: nullable(isTime), finishedAt: isTime, counts: empty,
  errorCode: oneOf("configuration", "google", "entra", "invalid_data", "limit", "timeout", "database", "shutdown"),
});
type Active = Decoded<typeof queued | typeof running>;
type Finished = Decoded<typeof succeeded | typeof failed>;
export type Run = Active | Finished;

function timestamp(time: string) {
  return time.slice(0, 19) + time.slice(20, -1).padEnd(9, "0");
}

export function advanced(current: string | null, previous: string | null) {
  return current !== null && (previous === null || timestamp(current) > timestamp(previous));
}

function active(value: unknown): value is Active {
  return queued(value) || (running(value) && !advanced(value.queuedAt, value.startedAt));
}

function finished(value: unknown): value is Finished {
  if (!succeeded(value) && !failed(value)) return false;
  if (value.startedAt === null) return value.errorCode === "timeout" && !advanced(value.queuedAt, value.finishedAt);
  return !advanced(value.queuedAt, value.startedAt) && !advanced(value.startedAt, value.finishedAt);
}

const status = shape({
  actorId: isUserId, mode: oneOf("enabled", "disabled", "configuration"), nextDueAt: nullable(isTime),
  current: nullable(active), latest: nullable(finished), lastSuccessAt: nullable(isTime), usableRoots: isCount,
});
export type SyncStatus = Decoded<typeof status>;

export async function loadSync(session: Session): Promise<SyncStatus> {
  const result = decode(status, await sessionRequest(session, path));
  const { mode, nextDueAt, current, latest, lastSuccessAt } = result;
  if ((mode === "enabled") !== (nextDueAt !== null) || (current && current.id === latest?.id) ||
      advanced(lastSuccessAt, latest?.finishedAt ?? null) ||
      (latest?.state === "succeeded" && advanced(latest.finishedAt, lastSuccessAt))) {
    throw new Error("Invalid sync status");
  }
  return result;
}

const accepted = shape({ actorId: isUserId, run: queued });
export async function startSync(session: Session): Promise<Decoded<typeof queued>> {
  const { run } = decode(accepted, await sessionRequest(session, path, {}));
  if (run.trigger !== "manual") throw new Error("Unexpected sync trigger");
  return run;
}
