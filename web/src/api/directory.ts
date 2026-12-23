import type { Directory, Session } from "./access.ts";
import { sessionRequest } from "./request.ts";
import { hasDuplicateGrant, isGrant } from "./grants.ts";
import { array, decode, isCount, isText, isTime, isUUID, nullable, oneOf, shape, type Check, type Decoded } from "./validation.ts";

declare const idKind: unique symbol;
type Id<Kind> = string & { readonly [idKind]: Kind };
export type UserId = Id<"user">;
export type AccountId = Id<"account">;
export type RunId = Id<"run">;
export const isUserId = (value: unknown): value is UserId => isUUID(value);
export const isAccountId = (value: unknown): value is AccountId => isUUID(value);
export const isRunId = (value: unknown): value is RunId => isUUID(value);

const revisions = { revision: isCount, accountRevision: isCount };
export const isOwner = shape({ userId: isUserId, ...revisions });
export type Owner = Decoded<typeof isOwner>;

const status = shape({ state: oneOf("archived", "disabled", "suspended", "unobserved"), count: isCount });
const userShape = shape({
  id: isUserId, name: isText, email: nullable(isText), ...revisions, grants: array(isGrant),
  googleCount: isCount, entraCount: isCount, missingCount: isCount, needsReview: oneOf(true, false),
  statuses: array(status), storeIds: array(isUUID), principal: nullable(isText),
});
export type User = Decoded<typeof userShape>;
export function isUser(value: unknown): value is User {
  if (!userShape(value) || hasDuplicateGrant(value.grants) ||
      new Set(value.storeIds).size !== value.storeIds.length ||
      new Set(value.statuses.map(item => item.state)).size !== value.statuses.length ||
      value.statuses.some(item => !item.count)) return false;
  const unavailable = value.statuses.reduce((n, item) => n + item.count, 0);
  const disabled = value.statuses.find(item => item.state === "disabled")?.count ?? 0;
  return disabled <= value.entraCount && unavailable - disabled <= value.googleCount &&
    unavailable + value.missingCount <= value.googleCount + value.entraCount &&
    (!value.missingCount || value.needsReview) && (!value.googleCount || value.email !== null);
}

export function checkCatalog(user: User, catalog?: Directory) {
  if (!catalog) return;
  for (const { role, scope } of user.grants) {
    const known = catalog.roles.some(item => item.code === role && item.scopes.includes(scope.kind));
    if (!known || (scope.kind === "rooftop" && !catalog.rooftops.some(site => site.id === scope.id)) ||
        (scope.kind === "dealership" && !catalog.dealerships.some(store => store.id === scope.id))) {
      throw new Error("Unknown role or scope");
    }
  }
}

const common = {
  id: isAccountId, userId: isUserId, displayName: isText, location: nullable(isText), lastSeenAt: nullable(isTime), missingSince: nullable(isTime),
};
const google = shape({
  ...common, provider: oneOf("google"), email: isText,
  state: oneOf("unobserved", "active", "suspended", "archived"), verifiedForLogin: oneOf(true, false),
});
const entra = shape({
  ...common, provider: oneOf("entra"), email: nullable(isText), upn: isText, userType: oneOf("Member", "Guest", "unknown"),
  state: oneOf("active", "disabled"), verifiedForLogin: oneOf(false),
});
export type Account = Decoded<typeof google | typeof entra>;
export function isAccount(value: unknown): value is Account {
  return entra(value) || (google(value) &&
    (!value.verifiedForLogin || value.state === "active" || value.state === "unobserved"));
}

export const pageSize = 10;
export const pageSizes = [pageSize, 25, 50, 100];
export const maxPage = 1_000_000;
export const queryLimit = 200;
const isPage = (n: unknown): n is number => isCount(n) && n > 0 && n <= maxPage;

function pageShape<T>(item: Check<T>) {
  return shape({ actorId: isUserId, page: isPage, total: isCount, items: array(item) });
}
export type Page<T> = Decoded<ReturnType<typeof pageShape<T>>>;

export async function loadPage<T>(session: Session, path: string, page: number, item: Check<T>, size = pageSize): Promise<Page<T>> {
  if (!pageSizes.includes(size)) throw new Error("Invalid page size");
  const url = path + (path.includes("?") ? "&" : "?") + "page=" + decode(isPage, page);
  const result = decode(pageShape(item), await sessionRequest(session, url));
  const available = Math.max(0, result.total - (page - 1) * size);
  if (result.page !== page || result.items.length !== Math.min(size, available)) throw new Error("Invalid page");
  return result;
}

export type UserFilters = { q?: string; role?: string; provider?: string; state?: string; store?: string; review?: boolean; page: number; size?: number };

export async function loadUsers(session: Session, { q, role, provider, review, page, state, store, size = pageSize }: UserFilters): Promise<Page<User>> {
  const query = new URLSearchParams();
  if (q?.trim()) query.set("q", q.trim());
  if (role) query.set("role", role);
  if (provider) query.set("provider", provider);
  if (review) query.set("review", "true");
  if (state) query.set("state", state);
  if (store) query.set("store", decode(isUUID, store));
  if (size !== pageSize) query.set("size", String(size));
  const result = await loadPage(session, "/api/users" + (query.size ? "?" + query : ""), page, isUser, size);
  for (const user of result.items) checkCatalog(user, session.catalog);
  return result;
}

const detail = shape({ actorId: isUserId, user: isUser, createdAt: isTime, firstSignedInAt: nullable(isTime) });
export type UserDetail = Decoded<typeof detail>;

export async function loadUser(session: Session, id: UserId): Promise<UserDetail> {
  const result = decode(detail, await sessionRequest(session, "/api/users/" + decode(isUserId, id)));
  if (result.user.id !== id) throw new Error("Unexpected user");
  checkCatalog(result.user, session.catalog);
  return result;
}

export async function loadAccounts(session: Session, id: UserId, page: number): Promise<Page<Account>> {
  const result = await loadPage(session, "/api/users/" + decode(isUserId, id) + "/accounts", page, isAccount);
  if (result.items.some(account => account.userId !== id)) throw new Error("Unexpected account owner");
  return result;
}
