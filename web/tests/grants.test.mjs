import { test } from "node:test";
import assert from "node:assert/strict";
import { accessPath, accessRequest } from "../src/api/access.ts";
import { loadUser } from "../src/api/directory.ts";
import { hasDuplicateGrant, isGrant } from "../src/api/grants.ts";

const actorId = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const rooftopId = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const store = { kind: "dealership", id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc" };
const local = { role: "runner", scope: store };
const roles = [{ code: "runner", label: "Runner", department: "Parts", actions: [], scopes: ["dealership"] }];
const catalog = { actorId, placements: [], domains: null, roles, rooftops: [{ id: rooftopId, name: "Site" }], dealerships: [{ id: store.id, name: "Store", rooftopId }] };
const user = {
  id: actorId, name: "Taylor Lake", email: null, grants: [local], revision: 7, accountRevision: 3,
  statuses: [], principal: null, storeIds: [], googleCount: 0, entraCount: 1, missingCount: 0, needsReview: false,
};
const detail = { actorId, user, createdAt: "2026-11-03T10:00:00Z", firstSignedInAt: null };
const session = { actorId, signal: new AbortController().signal, refresh: assert.fail, expire: assert.fail, catalog };
const update = { userId: user.id, revision: user.revision, accountRevision: user.accountRevision, after: user.grants };

test("one role can cover multiple stores and different roles can share a store", () => {
  const assignments = [local, { ...local, scope: { ...store, id: rooftopId } }, { role: "parts_manager", scope: store }];
  assert.ok(assignments.every(isGrant));
  assert.equal(hasDuplicateGrant(assignments), false);
  assert.equal(hasDuplicateGrant([...assignments, { ...local }]), true);
});

test("the catalog supplies roles and validates all grant references", async t => {
  const request = t.mock.method(globalThis, "fetch", async () => Response.json(catalog));
  assert.deepEqual(await accessRequest(session, accessPath), catalog);
  request.mock.mockImplementation(async () => Response.json(detail));
  assert.deepEqual(await loadUser(session, user.id), detail);
  for (const grant of [{ ...local, role: "missing" }, { ...local, scope: { kind: "corporate" } },
    { ...local, scope: { kind: "dealership", id: rooftopId } }]) {
    const changed = { ...user, grants: [grant] };
    request.mock.mockImplementation(async () => Response.json({ ...detail, user: changed }));
    await assert.rejects(loadUser(session, user.id), /Unknown role or scope/);
    request.mock.mockImplementation(async () => Response.json(changed));
    await assert.rejects(accessRequest(session, accessPath, update), /Unknown role or scope/);
  }
});

test("detail and save responses reject malformed grants before editing", async t => {
  const request = t.mock.method(globalThis, "fetch");
  for (const grants of [
    [local, local], [null], [{ ...local, role: "" }], [{ ...local, role: 1 }], [{ ...local, extra: true }],
    [{ ...local, scope: { kind: "corporate", id: store.id } }], [{ ...local, scope: { kind: "rooftop" } }],
    [{ ...local, scope: { kind: "dealership", id: "A" } }], [{ ...local, scope: { ...store, extra: true } }],
  ]) {
    const changed = { ...user, grants };
    request.mock.mockImplementation(async () => Response.json({ ...detail, user: changed }));
    await assert.rejects(loadUser(session, user.id), /Invalid directory data/);
    request.mock.mockImplementation(async () => Response.json(changed));
    await assert.rejects(accessRequest(session, accessPath, update), /Invalid directory data/);
  }
  for (const changed of [{ ...user, accountRevision: 4 }, { ...user, id: rooftopId }]) {
    request.mock.mockImplementation(async () => Response.json(changed));
    await assert.rejects(accessRequest(session, accessPath, update), /Unexpected user/);
  }
});
