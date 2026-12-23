import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { displayDate, initials } from "../src/format.ts";
import { loadAccount, loginNotice, logout } from "../src/api/account.ts";
import { accessRequest } from "../src/api/access.ts";

const profile = {
  name: "Taylor Lake",
  email: "taylor@example.test",
  picture: "",
  domain: "example.test",
  joinedAt: "2026-11-03T10:00:00Z",
  signedInAt: "2026-12-01T10:00:00Z",
  expiresAt: "2026-12-01T18:00:00Z",
  id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  actions: {},
};

test("a profile always comes from /api/me without browser caching", async t => {
  const request = t.mock.method(globalThis, "fetch", async () => Response.json(profile));
  const controller = new AbortController();
  assert.deepEqual(await loadAccount(controller.signal), { status: "signedIn", profile });
  const [path, options] = request.mock.calls[0].arguments;
  assert.equal(path, "/api/me");
  assert.equal(options.cache, "no-store");
  assert.equal(options.signal.aborted, false);
  controller.abort();
  assert.equal(options.signal.aborted, true);
  assert.equal(initials("Taylor J. Lake"), "TL");
  assert.equal(initials("Taylor"), "T");
  assert.ok(displayDate(profile.joinedAt, false).length > 0);
});

test("profiles require exact fields, user UUIDs and UTC timestamps", async t => {
  const request = t.mock.method(globalThis, "fetch");
  const { signal } = new AbortController();
  for (const invalid of [
    { id: "abc" }, { picture: undefined }, { extra: true }, { name: " " },
    { joinedAt: "2026-11-03" }, { signedInAt: "2026-12-01T10:00:00+01:00" },
    { expiresAt: "2026-02-29T18:00:00Z" },
  ]) {
    request.mock.mockImplementation(async () => Response.json({ ...profile, ...invalid }));
    await assert.rejects(loadAccount(signal), /Invalid profile/);
  }
});

test("profiles require a map of scoped actions", async t => {
  const request = t.mock.method(globalThis, "fetch");
  const { signal } = new AbortController();
  for (const actions of [{}, {
    global: ["hub.access.view"], corporate: ["it.tickets.view"],
    "rooftop/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb": ["it.tickets.view"],
    "dealership/cccccccc-cccc-4ccc-8ccc-cccccccccccc": ["it.tickets.edit"],
  }]) {
    const value = { ...profile, actions };
    request.mock.mockImplementation(async () => Response.json(value));
    assert.deepEqual(await loadAccount(signal), { status: "signedIn", profile: value });
  }
  for (const actions of [
    undefined, null, true, "true", [], { global: true }, { corporate: [1] },
    { globla: [] }, { "global/A": [] }, { "corporate/": [] }, { rooftop: [] },
    { "dealership/": [] }, { "rooftop/A/B": [] }, { "rooftop/A": [] },
  ]) {
    request.mock.mockImplementation(async () => Response.json({ ...profile, actions }));
    await assert.rejects(loadAccount(signal), /Invalid profile/);
  }
});

test("only 401 means signed out", async t => {
  const request = t.mock.method(globalThis, "fetch", async () => new Response(null, { status: 401 }));
  const signal = new AbortController().signal;
  assert.deepEqual(await loadAccount(signal, "Welcome"), { status: "guest", message: "Welcome" });
  request.mock.mockImplementation(async () => new Response(null, { status: 503 }));
  await assert.rejects(loadAccount(signal), /failed/);
  request.mock.mockImplementation(async () => Response.json({ ...profile, expiresAt: "" }));
  await assert.rejects(loadAccount(signal), /Invalid/);
});

test("grant writes use JSON PUT without caching and distinguish access conflicts", async t => {
  const request = t.mock.method(globalThis, "fetch");
  const session = { actorId: profile.id, signal: new AbortController().signal, refresh: assert.fail, expire: assert.fail };
  const body = { userId: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", revision: 17, accountRevision: 2, after: [] };
  for (const error of ["last_root", "stale_grants", "stale_accounts"]) {
    request.mock.mockImplementation(async () => Response.json({ error }, { status: 409 }));
    await assert.rejects(accessRequest(session, "/api/access", body), { message: error });
  }
  const [path, options] = request.mock.calls[0].arguments;
  assert.equal(path, "/api/access");
  assert.equal(options.cache, "no-store");
  assert.equal(options.method, "PUT");
  assert.equal(options.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(options.body), { ...body, expectedActorId: session.actorId });
});

test("late access responses cannot expire or refresh a replacement session", async t => {
  const request = t.mock.method(globalThis, "fetch");
  for (const status of [200, 401, 403, 409, 503]) {
    const controller = new AbortController();
    const session = { actorId: profile.id, signal: controller.signal, refresh: assert.fail, expire: assert.fail };
    request.mock.mockImplementation(async () => Response.json({}, { status }));
    const pending = accessRequest(session, "/api/access");
    controller.abort();
    await assert.rejects(pending, { name: "AbortError" });
  }
});

test("callback messages only come from known codes", () => {
  assert.match(loginNotice("?error=workspace"), /work account/);
  assert.match(loginNotice("?error=cancelled"), /cancelled/);
  assert.equal(loginNotice("?error=arbitrary-text"), undefined);
  assert.equal(loginNotice(""), undefined);
});

test("logout requires an explicit success response", async t => {
  const request = t.mock.method(globalThis, "fetch", async () => new Response(null, { status: 204 }));
  await logout();
  const [path, options] = request.mock.calls[0].arguments;
  assert.equal(path, "/api/logout");
  assert.equal(options.method, "POST");
  request.mock.mockImplementation(async () => new Response(null, { status: 503 }));
  await assert.rejects(logout(), /failed/);
});

test("manifest names real PNGs with installable dimensions", async () => {
  const folder = new URL("../public/", import.meta.url);
  const manifest = JSON.parse(await readFile(new URL("manifest.webmanifest", folder), "utf8"));
  assert.equal(manifest.display, "standalone");
  for (const size of ["192x192", "512x512"]) {
    assert.ok(manifest.icons.some(icon => icon.sizes === size && !icon.purpose));
  }
  for (const icon of manifest.icons) {
    const png = await readFile(new URL(icon.src.slice(1), folder));
    assert.equal(png.toString("ascii", 1, 4), "PNG");
    assert.equal(icon.sizes, `${png.readUInt32BE(16)}x${png.readUInt32BE(20)}`);
  }
});
