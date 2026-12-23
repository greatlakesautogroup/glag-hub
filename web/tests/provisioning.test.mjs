import assert from "node:assert/strict";
import { test } from "node:test";
import { changeAccount, createAccount, placementOptions, savePlacement, writeFailure } from "../src/api/provisioning.ts";

const actorId = "abc14738-5a40-46e2-9f2e-327300000001";
const userId = "abc14738-5a40-46e2-9f2e-327300000002";
const session = { actorId, signal: new AbortController().signal, refresh: assert.fail, expire: assert.fail };
const user = { id: userId, revision: 2, accountRevision: 4 };
const store = { dealershipId: "abc14738-5a40-46e2-9f2e-327300000003", revision: 3, googlePath: "/North", entraOffice: "North" };
const google = {
  id: "abc14738-5a40-46e2-9f2e-327300000004", userId, provider: "google", state: "active",
  lastSeenAt: "2026-12-21T12:00:00Z", missingSince: null,
};
const entra = { ...google, provider: "entra", upn: "a@example.test" };

test("reject invalid targets before sending a provider request", async t => {
  const fetch = t.mock.method(globalThis, "fetch", assert.fail);
  for (const change of [
    { kind: "delete", account: google, confirmedUpn: "a@example.test" },
    { kind: "delete", account: entra, confirmedUpn: "A@example.test" },
    { kind: "archive", account: entra },
    { kind: "unarchive", account: google },
    { kind: "archive", account: { ...google, userId: actorId } },
    { kind: "archive", account: { ...google, lastSeenAt: null } },
    { kind: "archive", account: { ...google, missingSince: google.lastSeenAt } },
    { kind: "archive", account: { ...google, state: "archived" } },
    { kind: "move", account: { ...google, state: "unobserved" }, placement: store },
  ]) await assert.rejects(changeAccount(session, user, change), /stale_accounts/);
  for (const placement of [{ ...store, revision: 0 }, { ...store, googlePath: "" }]) {
    await assert.rejects(createAccount(session, placement, { provider: "google" }), /placement_changed/);
    await assert.rejects(changeAccount(session, user, { kind: "move", account: google, placement }), /placement_changed/);
  }
  await assert.rejects(createAccount(session, { ...store, entraOffice: "" }, { provider: "entra" }), /placement_changed/);
  assert.equal(fetch.mock.callCount(), 0);
});

test("verify store, revision and both values before accepting a mapping", async t => {
  const saved = { ...store, revision: 4 };
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(saved));
  assert.deepEqual(await savePlacement(session, store), saved);
  for (const value of [{ revision: 3 }, { dealershipId: userId }, { googlePath: "/East" }, { entraOffice: "East" }]) {
    fetch.mock.mockImplementation(async () => Response.json({ ...saved, ...value }));
    await assert.rejects(savePlacement(session, store), /Invalid placement/);
  }
});

test("receipt for another owner or actor cannot report success", async t => {
  const refresh = t.mock.fn();
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json({ actorId, userId: actorId }));
  await assert.rejects(changeAccount(session, user, { kind: "archive", account: google }), /Unexpected owner/);
  fetch.mock.mockImplementation(async () => Response.json({ actorId: userId, userId }));
  await assert.rejects(createAccount({ ...session, refresh }, store, { provider: "entra" }), /session changed/);
  fetch.mock.mockImplementation(async () => Response.json({ actorId: userId, google: [], entra: [], pairs: [] }));
  await assert.rejects(placementOptions({ ...session, refresh }), /session changed/);
  assert.equal(refresh.mock.callCount(), 2);
});

test("errors outside the conflict catalog stay out of provider messages", () => {
  for (const code of ["provider_denied", "provider_rejected", "duplicate_account", "sync_busy", "last_root"]) {
    assert.equal(writeFailure(new Error(code)).kind, "refused");
  }
  for (const code of ["domain_changed", "sync_unavailable", "placement_changed", "stale_accounts"]) {
    assert.equal(writeFailure(new Error(code)).kind, "stale");
  }
  for (const failure of [new Error("unconfirmed"), new Error("private error"), undefined]) {
    const result = writeFailure(failure);
    assert.equal(result.kind, "unknown");
    assert.doesNotMatch(result.message, /private/);
  }
});
