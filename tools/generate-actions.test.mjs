import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import catalog from "../api/actions.json" with { type: "json" };
import { generate } from "./generate-actions.mjs";

const read = async path => (await readFile(new URL(path, import.meta.url), "utf8")).replaceAll("\r\n", "\n");

test("global Root holds the Hub actions and positions confer no administration rights", () => {
  const root = catalog.roles.find(role => role.code === "root");
  assert.deepEqual(root.actions.toSorted(), catalog.actions.filter(code => code.startsWith("hub.")).toSorted());
  for (const role of catalog.roles.filter(role => role !== root)) {
    assert.ok(!role.actions.some(action => action.startsWith("hub.")), role.code);
    assert.ok(!role.scopes.includes("global"), role.code);
  }
});

test("IT is corporate, and store positions can cover one dealership or a rooftop", () => {
  const it = catalog.roles.filter(role => role.department === "IT");
  assert.deepEqual(it.map(role => role.label).toSorted(), ["IT", "IT Director"]);
  for (const role of it) assert.deepEqual(role.scopes, ["corporate"]);
  const finance = catalog.roles.filter(role => role.department === "Finance");
  assert.deepEqual(Object.fromEntries(finance.map(role => [role.label, role.scopes])), {
    "Finance Director": ["corporate"], "Finance Manager": ["rooftop", "dealership"],
  });
});

test("SQL, Go and TypeScript match the access catalog", async () => {
  const { sql, go, ts } = generate(catalog);
  assert.ok((await read("../api/schema.sql")).includes(sql));
  assert.equal(await read("../api/actions.go"), go);
  assert.equal(await read("../web/src/api/actions.ts"), ts);
});

test("actions and scope ID rules need no role assignment", () => {
  const { sql, go, ts } = generate({
    actions: ["audit.read"], scopesWithoutId: ["global", "company"], scopesWithId: ["site"],
    roles: [{ code: "root", label: "Root", department: "Administration", scopes: ["global"], actions: [] }],
  });
  assert.match(sql, /\('audit\.read'\)/);
  assert.ok(sql.includes("('company', false)") && sql.includes("('site', true)"));
  assert.equal(sql.match(/audit\.read/g).length, 1);
  assert.match(go, /const actionAuditRead action = "audit\.read"/);
  assert.ok(go.includes('[]scopeKind{"site"}'));
  assert.ok(ts.includes('"audit.read"'));
  assert.ok(ts.includes('scopesWithId = ["site"]'));
});

test("a role references existing scopes and actions without changing the generated types", () => {
  const role = { code: "auditor", label: "Owner's auditor", department: "Audit", scopes: ["global"], actions: ["hub.access.view"] };
  const { go, ts, sql } = generate({ ...catalog, roles: [...catalog.roles, role] });
  const original = generate(catalog);
  assert.equal(go, original.go);
  assert.equal(ts, original.ts);
  assert.ok(sql.includes(JSON.stringify(role).replaceAll("'", "''")));
});

test("invalid roles fail before generation", () => {
  const role = { code: "auditor", label: "Auditor", department: "Audit", scopes: ["global"], actions: ["hub.access.view"] };
  for (const invalid of [
    { department: undefined }, { department: " " }, { department: "A\0B" },
    { code: "root" }, { code: "Bad code" }, { label: " " }, { scopes: [] }, { scopes: ["unknown"] },
    { scopes: ["global", "global"] }, { actions: ["missing"] }, { actions: ["hub.access.view", "hub.access.view"] },
  ]) {
    assert.throws(() => generate({ ...catalog, roles: [...catalog.roles, { ...role, ...invalid }] }), /role/);
  }
  assert.throws(() => generate({ ...catalog, roles: [] }), /Root/);
  assert.throws(() => generate({ ...catalog, roles: [{ ...role, code: "root", scopes: ["corporate"] }] }), /Root/);
});

test("catalog keys must be safe and unambiguous in every output", () => {
  assert.throws(() => generate({ ...catalog, actions: ["audit'read"] }), /Invalid action/);
  assert.throws(() => generate({ ...catalog, actions: ["audit.read", "audit_read"] }), /Duplicate action/);
  assert.throws(() => generate({ ...catalog, scopesWithId: ["global"] }), /Duplicate scopeKind/);
});
