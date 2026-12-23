import { array, isText, isUUID, oneOf, record, shape, type Decoded } from "./validation.ts";
import { scopesWithId, scopesWithoutId } from "./actions.ts";

const scopeKinds = [...scopesWithoutId, ...scopesWithId];
type KindWithId = typeof scopesWithId[number];
type KindWithoutId = typeof scopesWithoutId[number];

export type Scope =
  | { kind: KindWithoutId; id?: never }
  | { kind: KindWithId; id: string };

export type ScopeKey = KindWithoutId | `${KindWithId}/${string}`;

const isCode = (code: unknown): code is string =>
  typeof code === "string" && /^[a-z][a-z0-9_]*$/.test(code);

const roleShape = shape({
  code: isCode, label: isText, department: isText, scopes: array(oneOf(...scopeKinds)), actions: array(isText),
});
export type Role = Decoded<typeof roleShape>;
export type Grant = { role: Role["code"]; scope: Scope };

export function isRole(value: unknown): value is Role {
  return roleShape(value) && value.scopes.length > 0 &&
    new Set(value.actions).size === value.actions.length &&
    new Set(value.scopes).size === value.scopes.length;
}

function validScope(kind: unknown, ids: unknown[]) {
  return (ids.length === 0 && scopesWithoutId.some(k => k === kind)) ||
    (ids.length === 1 && scopesWithId.some(k => k === kind) && isUUID(ids[0]));
}

export function isGrant(value: unknown): value is Grant {
  if (!record(value) || Object.keys(value).length !== 2 || !isCode(value.role) || !record(value.scope)) return false;
  const { scope } = value;
  const ids = "id" in scope ? [scope.id] : [];
  return Object.keys(scope).length === ids.length + 1 && validScope(scope.kind, ids);
}

export function isScopeKey(key: string): key is ScopeKey {
  const [kind, ...ids] = key.split("/");
  return validScope(kind, ids);
}

export function scopeValue(scope: Scope): ScopeKey {
  return scope.id === undefined ? scope.kind : `${scope.kind}/${scope.id}`;
}

export function hasDuplicateGrant(grants: Grant[]) {
  const keys = grants.map(({ role, scope }) => `${role}/${scopeValue(scope)}`);
  return new Set(keys).size !== keys.length;
}
