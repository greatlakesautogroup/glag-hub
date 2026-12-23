import { test } from "node:test";
import assert from "node:assert/strict";
import { decideAccount, decisionFor, isAccountEvent, loadHistory, loadMatches } from "../src/api/accountDecisions.ts";

const actorId = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const accountId = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const otherAccountId = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const fromUserId = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";
const toUserId = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee";
const runId = "ffffffff-ffff-4fff-8fff-ffffffffffff";
const time = "2026-12-21T10:00:00.120Z";
const session = {
  actorId, signedInAt: time, signal: new AbortController().signal, refresh: assert.fail, expire: assert.fail,
  catalog: { actorId, placements: [], domains: null, roles: [], rooftops: [], dealerships: [] },
};
const user = {
  id: fromUserId, name: "Alex Lake", email: "alex@example.test", revision: 4, accountRevision: 6,
  grants: [], statuses: [], principal: null, storeIds: [], googleCount: 2, entraCount: 0, missingCount: 0, needsReview: true,
};
const account = {
  id: accountId, userId: user.id, provider: "google", displayName: user.name, email: user.email,
  state: "active", location: null, lastSeenAt: time, missingSince: null, verifiedForLogin: true,
};
const match = {
  user: { ...user, id: toUserId, revision: 3, accountRevision: 7 },
  account: { ...account, id: otherAccountId, userId: toUserId },
  reasons: ["exact", "localPart", "name", "multiple", "existingOwners"],
};
const source = { userId: user.id, revision: 4, accountRevision: 6 };
const target = { userId: toUserId, revision: 3, accountRevision: 7 };
const pair = { accountId, source, otherAccountId, target };
const page = item => ({ actorId, page: 2, total: 11, items: [item] });

test("suggestions require ordered evidence, another owner and a valid catalog", async t => {
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(page(match)));
  assert.deepEqual(await loadMatches(session, account, 2), page(match));
  assert.equal(fetch.mock.calls[0].arguments[0], `/api/accounts/${accountId}/matches?page=2`);
  for (const bad of [
    { user }, { user, account: { ...match.account, userId: user.id } }, { account: { ...match.account, id: accountId } },
    { user: { ...match.user, grants: [{ role: "unknown", scope: { kind: "global" } }] } },
    { reasons: [] }, { reasons: ["name"] }, { reasons: ["unknown", "existingOwners"] },
    { reasons: ["existingOwners"] }, { reasons: ["name", "name", "existingOwners"] },
    { reasons: ["name", "alias", "existingOwners"] }, { reasons: ["name", "existingOwners", "reusedAddress"] },
    { otherAccountId },
  ]) {
    fetch.mock.mockImplementation(async () => Response.json(page({ ...match, ...bad })));
    await assert.rejects(loadMatches(session, account, 2));
  }
});

const discovered = {
  id: "00000000-0000-4000-8000-000000000001", occurredAt: time, kind: "discovered", accountId,
  otherAccountId: null, fromUserId: null, toUserId, actorId: null, actorName: null, runId,
};
const linked = { ...discovered, kind: "linked", actorId, actorName: "Taylor Lake", runId: null, otherAccountId, fromUserId };

test("history rejects impossible event references and includes either side of a pair", async t => {
  for (const valid of [
    discovered, { ...discovered, actorId: toUserId, actorName: "Jordan Stone", runId: null },
    { ...discovered, kind: "autoLinked", otherAccountId },
    linked, { ...linked, kind: "split", otherAccountId: null },
    { ...linked, kind: "separated", fromUserId: null, toUserId: null },
    { ...discovered, kind: "missing", toUserId: null }, { ...discovered, kind: "returned", toUserId: null },
  ]) assert.ok(isAccountEvent(valid), valid.kind);
  for (const bad of [
    { actorId }, { runId: null }, { runId: null, actorId }, { fromUserId }, { kind: "missing" },
    { kind: "autoLinked" }, { kind: "unexpected" }, { otherAccountId: undefined }, { occurredAt: "today" },
    { id: 1 }, { extra: true }, { runId: "run" },
  ]) assert.ok(!isAccountEvent({ ...discovered, ...bad }));
  for (const bad of [
    { kind: "split" }, { kind: "separated" }, { otherAccountId: accountId }, { fromUserId: toUserId },
    { actorId: null, runId }, { actorId: "actor" }, { actorName: null }, { actorName: "" }, { otherAccountId: null }, { fromUserId: null },
  ]) assert.ok(!isAccountEvent({ ...linked, ...bad }));
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(page(linked)));
  assert.deepEqual(await loadHistory(session, otherAccountId, 2), page(linked));
  assert.equal(fetch.mock.calls[0].arguments[0], `/api/accounts/${otherAccountId}/history?page=2`);
  fetch.mock.mockImplementation(async () => Response.json(page(discovered)));
  await assert.rejects(loadHistory(session, otherAccountId, 2), /Unexpected history/);
});

test("each decision sends only the selected accounts, captured revisions and current actor", async t => {
  const fetch = t.mock.method(globalThis, "fetch");
  const current = { user, account };
  for (const [proposal, wire, userId] of [
    [{ kind: "link", source: current, target: match }, { kind: "link", ...pair }, toUserId],
    [{ kind: "separate", source: current, target: match }, { kind: "separate", ...pair }, fromUserId],
    [{ kind: "split", source: current }, { kind: "split", source, accountId }, toUserId],
  ]) {
    const result = { actorId, userId };
    fetch.mock.mockImplementation(async () => Response.json(result));
    assert.deepEqual(await decideAccount(session, decisionFor(proposal)), result);
    const [path, options] = fetch.mock.calls.at(-1).arguments;
    assert.equal(path, "/api/account-decisions");
    assert.equal(options.method, "POST");
    assert.equal(options.cache, "no-store");
    assert.equal(options.headers["Content-Type"], "application/json");
    assert.deepEqual(JSON.parse(options.body), { ...wire, expectedActorId: actorId });
  }
  assert.equal(fetch.mock.callCount(), 3);
});

test("invalid decisions and stale selections fail before a request", async t => {
  const fetch = t.mock.method(globalThis, "fetch", assert.fail);
  assert.throws(() => decisionFor({ kind: "split", source: { user, account: match.account } }), /stale_accounts/);
  assert.throws(() => decisionFor({ kind: "link", source: { user, account }, target: { user, account: match.account } }), /stale_accounts/);
  for (const bad of [
    { kind: "split" }, { kind: "merge" }, { target: source }, { target: null }, { otherAccountId: accountId },
    { accountId: "bad" }, { source: { ...source, revision: -1 } }, { target: { ...target, accountRevision: undefined } },
    { expectedActorId: actorId }, { extra: true },
  ]) await assert.rejects(decideAccount(session, { kind: "link", ...pair, ...bad }), /Invalid directory data/);
  assert.equal(fetch.mock.callCount(), 0);
});

test("a stale or inconsistent decision response cannot select a new owner", async t => {
  const fetch = t.mock.method(globalThis, "fetch");
  const link = { kind: "link", ...pair };
  fetch.mock.mockImplementation(async () => Response.json({ error: "stale_accounts" }, { status: 409 }));
  await assert.rejects(decideAccount(session, link), /stale_accounts/);
  for (const [decision, userId] of [
    [link, fromUserId], [{ ...link, kind: "separate" }, toUserId], [{ kind: "split", accountId, source }, fromUserId],
  ]) {
    fetch.mock.mockImplementation(async () => Response.json({ actorId, userId }));
    await assert.rejects(decideAccount(session, decision), /Unexpected owner/);
  }
  const refresh = t.mock.fn();
  fetch.mock.mockImplementation(async () => Response.json({ actorId: fromUserId, userId: toUserId }));
  await assert.rejects(decideAccount({ ...session, refresh }, link), /session changed/);
  assert.equal(refresh.mock.callCount(), 1);
  const controller = new AbortController();
  const pending = decideAccount({ ...session, signal: controller.signal }, link);
  controller.abort();
  await assert.rejects(pending, { name: "AbortError" });
});
