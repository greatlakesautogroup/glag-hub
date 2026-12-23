import { test } from "node:test";
import assert from "node:assert/strict";
import { loadSync, startSync } from "../src/api/directorySync.ts";

const actorId = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const id = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const queuedAt = "2026-12-01T12:30:10Z";
const startedAt = "2026-12-01T12:30:10.123456Z";
const finishedAt = "2026-12-01T12:30:10.123457Z";
const counts = { google: 10, entra: 12, usersCreated: 5, autoLinked: 4, newlyMissing: 1, reviewUsers: 2 };
const queued = {
  id, trigger: "manual", state: "queued", queuedAt, startedAt: null, finishedAt: null, errorCode: null, counts: null,
};
const running = { ...queued, trigger: "daily", state: "running", startedAt };
const succeeded = { ...running, state: "succeeded", finishedAt, counts };
const failed = { ...running, state: "failed", finishedAt, errorCode: "google" };
const idle = {
  actorId, mode: "enabled", nextDueAt: "2026-12-02T12:30:10Z", current: null, latest: null,
  lastSuccessAt: null, usableRoots: 1,
};
const session = { actorId, signal: new AbortController().signal, expire: assert.fail, refresh: assert.fail };

test("active and finished sync states have separate fields and chronological timestamps", async t => {
  const fetch = t.mock.method(globalThis, "fetch");
  for (const report of [
    idle, { ...idle, current: queued }, { ...idle, current: running },
    { ...idle, latest: succeeded, lastSuccessAt: finishedAt },
    { ...idle, latest: failed, lastSuccessAt: queuedAt },
    { ...idle, latest: { ...failed, startedAt: null, errorCode: "timeout" } },
    { ...idle, mode: "disabled", nextDueAt: null, usableRoots: 0 },
    { ...idle, mode: "configuration", nextDueAt: null },
  ]) {
    fetch.mock.mockImplementation(async () => Response.json(report));
    assert.deepEqual(await loadSync(session), report);
  }
  for (const invalid of [
    { latest: queued }, { latest: running }, { current: succeeded }, { current: failed },
    { mode: "disabled" }, { mode: "other" }, { nextDueAt: null }, { usableRoots: -1 },
    { current: { ...queued, startedAt } }, { current: { ...queued, state: "running" } },
    { current: { ...running, queuedAt: finishedAt } }, { current: { ...running, errorCode: "limit" } },
    { current: { ...running, trigger: "timer" } }, { current: { ...running, id: "bad" } },
    { current: { ...running, finishedAt } }, { current: { ...running, counts } },
    { latest: { ...failed, errorCode: "private provider message" } }, { latest: { ...failed, counts } },
    { latest: { ...failed, startedAt: null } }, { latest: { ...failed, finishedAt: queuedAt } },
    { latest: { ...succeeded, counts: { ...counts, google: -1 } }, lastSuccessAt: finishedAt },
    { latest: { ...succeeded, counts: null }, lastSuccessAt: finishedAt },
    { latest: { ...succeeded, errorCode: "shutdown" }, lastSuccessAt: finishedAt },
    { latest: succeeded, lastSuccessAt: queuedAt }, { lastSuccessAt: finishedAt },
    { latest: failed, current: running }, { latest: { ...failed, raw: "hidden" } },
    { lastSuccessAt: undefined }, { extra: true },
  ]) {
    fetch.mock.mockImplementation(async () => Response.json({ ...idle, ...invalid }));
    await assert.rejects(loadSync(session), /Invalid/);
  }
});

test("manual sync submits one expected actor and accepts only its queued run", async t => {
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json({ actorId, run: queued }, { status: 202 }));
  assert.deepEqual(await startSync(session), queued);
  assert.equal(fetch.mock.callCount(), 1);
  const [path, options] = fetch.mock.calls[0].arguments;
  assert.equal(path, "/api/directory-sync");
  assert.equal(options.method, "POST");
  assert.equal(options.cache, "no-store");
  assert.deepEqual(JSON.parse(options.body), { expectedActorId: actorId });
  for (const run of [{ ...queued, trigger: "daily" }, running, succeeded, failed]) {
    fetch.mock.mockImplementation(async () => Response.json({ actorId, run }, { status: 202 }));
    await assert.rejects(startSync(session));
  }
  for (const error of ["sync_busy", "sync_unavailable"]) {
    fetch.mock.mockImplementation(async () => Response.json({ error }, { status: 409 }));
    await assert.rejects(startSync(session), { message: error });
  }
});

test("a mismatched actor refreshes the session unless the request was superseded", async t => {
  const refresh = t.mock.fn();
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json({ ...idle, actorId: id }));
  await assert.rejects(loadSync({ ...session, refresh }), /session changed/);
  fetch.mock.mockImplementation(async () => Response.json({ actorId: id, run: queued }, { status: 202 }));
  await assert.rejects(startSync({ ...session, refresh }), /session changed/);
  const controller = new AbortController();
  const write = startSync({ ...session, signal: controller.signal, refresh });
  controller.abort();
  await assert.rejects(write, { name: "AbortError" });
  assert.equal(refresh.mock.callCount(), 2);
});
