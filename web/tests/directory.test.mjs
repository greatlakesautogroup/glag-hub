import { test } from "node:test";
import assert from "node:assert/strict";
import { accessPath, accessRequest } from "../src/api/access.ts";
import { isAccount, isOwner, isUser, loadAccounts, loadUser, loadUsers } from "../src/api/directory.ts";

const actorId = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const id = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const accountId = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const other = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";
const time = "2026-12-01T12:30:10.123456Z";
const user = {
  id, name: "Taylor Lake", email: "taylor@example.test", revision: 1, accountRevision: 2, grants: [],
  statuses: [], principal: null, storeIds: [], googleCount: 1, entraCount: 1, missingCount: 1, needsReview: true,
};
const google = {
  id: accountId, userId: id, displayName: user.name, provider: "google", email: user.email, state: "active",
  location: null, lastSeenAt: time, missingSince: null, verifiedForLogin: true,
};
const entra = {
  ...google, id: other, provider: "entra", email: null, state: "disabled", verifiedForLogin: false,
  upn: "taylor#ext#@tenant.test", userType: "Guest", missingSince: time,
};
const detail = { actorId, user, createdAt: time, firstSignedInAt: null };
const catalog = { actorId, placements: [], domains: null, roles: [], rooftops: [], dealerships: [] };
const session = { actorId, catalog, signal: new AbortController().signal, expire: assert.fail, refresh: assert.fail };

test("direct detail and paged reads track the selected user and encode filters", async t => {
  const result = { actorId, page: 2, total: 11, items: [user] };
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(result));
  assert.deepEqual(await loadUsers(session, { q: " A+B % ", role: "role:none", provider: "both", review: true, page: 2 }), result);
  assert.equal(fetch.mock.calls[0].arguments[0], "/api/users?q=A%2BB+%25&role=role%3Anone&provider=both&review=true&page=2");
  const empty = { ...result, total: 8, items: [] };
  fetch.mock.mockImplementation(async () => Response.json(empty));
  assert.deepEqual(await loadUsers(session, { q: " ", role: "none", page: 2 }), empty);
  assert.equal(fetch.mock.calls[1].arguments[0], "/api/users?role=none&page=2");
  fetch.mock.mockImplementation(async () => Response.json(detail));
  assert.deepEqual(await loadUser(session, id), detail);
  assert.equal(fetch.mock.calls[2].arguments[0], "/api/users/" + id);
  const page = { actorId, page: 1, total: 2, items: [google, entra] };
  fetch.mock.mockImplementation(async () => Response.json(page));
  assert.deepEqual(await loadAccounts(session, id, 1), page);
  assert.equal(fetch.mock.calls[3].arguments[0], "/api/users/" + id + "/accounts?page=1");
  for (const { arguments: [, options] } of fetch.mock.calls) {
    assert.equal(options.cache, "no-store");
    assert.ok(options.signal);
  }
});

test("closed account, owner, and user shapes reject invalid identities and states", () => {
  for (const valid of [
    google, entra, { ...google, state: "unobserved", lastSeenAt: null },
    { ...google, state: "archived", verifiedForLogin: false },
  ]) assert.ok(isAccount(valid));
  for (const invalid of [
    { id: 7 }, { userId: "user" }, { provider: "unknown" }, { state: "disabled" },
    { email: null }, { provider: "entra" }, { upn: "address" }, { state: "suspended" },
    { lastSeenAt: "2026-02-30T00:00:00Z" }, { missingSince: "missing" }, { externalId: "123" },
  ]) assert.ok(!isAccount({ ...google, ...invalid }));
  for (const invalid of [{ upn: "" }, { userType: "Visitor" }, { state: "suspended" }, { verifiedForLogin: true }]) {
    assert.ok(!isAccount({ ...entra, ...invalid }));
  }
  for (const invalid of [
    { id: "a" }, { revision: 0.1 }, { accountRevision: -1 }, { name: " " },
    { statuses: [{ state: "disabled", count: 2 }] }, { statuses: [{ state: "archived", count: 0 }] },
    { statuses: [{ state: "suspended", count: 1 }, { state: "suspended", count: 1 }] },
    { statuses: [{ state: "active", count: 1 }] }, { storeIds: [id, id] },
    { missingCount: 3 }, { needsReview: false }, { email: null }, { extra: true },
  ]) assert.ok(!isUser({ ...user, ...invalid }));
  assert.ok(isUser({ ...user, statuses: [{ state: "archived", count: 1 }] }));
  assert.ok(isOwner({ userId: id, revision: 0, accountRevision: 1 }));
  assert.ok(!isOwner({ userId: id, revision: 0 }));
  assert.ok(!isOwner({ userId: "user", revision: 0, accountRevision: 0 }));
});

test("catalog and page decoders reject invalid references and stale targets", async t => {
  const fetch = t.mock.method(globalThis, "fetch");
  for (const extra of [
    { users: [] }, { roles: [{ code: "admin", label: "Admin", department: "Administration", actions: [], scopes: ["invalid"] }] },
    { roles: [{ code: "it", label: "IT", department: " ", actions: [], scopes: ["corporate"] }] },
    { rooftops: [{ id: "site", name: "West" }] }, { dealerships: [{ id, rooftopId: other, name: "A" }] },
    { rooftops: [{ id, name: "A" }, { id, name: "B" }] },
  ]) {
    fetch.mock.mockImplementation(async () => Response.json({ ...catalog, ...extra }));
    await assert.rejects(accessRequest(session, accessPath));
  }
  for (const extra of [
    { page: 2 }, { actorId: undefined }, { total: 0 }, { items: null }, { items: [{ ...google, userId: other }] },
    { items: Array(11).fill(google), total: 11 },
  ]) {
    fetch.mock.mockImplementation(async () => Response.json({ actorId, page: 1, total: 1, items: [google], ...extra }));
    await assert.rejects(loadAccounts(session, id, 1));
  }
  fetch.mock.mockImplementation(async () => Response.json(detail));
  await assert.rejects(loadUser(session, other), /Unexpected user/);
  await assert.rejects(loadUser(session, "bad"));
  await assert.rejects(loadUsers(session, { page: 0 }));
});

test("late pages cannot refresh a replacement session", async t => {
  const refresh = t.mock.fn();
  t.mock.method(globalThis, "fetch", async () => Response.json({ ...detail, actorId: other }));
  await assert.rejects(loadUser({ ...session, refresh }, id), /session changed/);
  assert.equal(refresh.mock.callCount(), 1);
  const controller = new AbortController();
  const read = loadUser({ ...session, refresh, signal: controller.signal }, id);
  controller.abort();
  await assert.rejects(read, { name: "AbortError" });
  assert.equal(refresh.mock.callCount(), 1);
});
