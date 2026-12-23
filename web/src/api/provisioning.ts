import { isPlacement, type Directory, type Placement, type Session } from "./access.ts";
import { array, decode, isCount, isText, shape } from "./validation.ts";
import { isUserId, type Account, type User } from "./directory.ts";
import { sessionRequest } from "./request.ts";

export type Provider = Account["provider"];
export type Change = Operation["kind"];
export const providers = {
  google: { name: "Google", title: "Google Workspace", location: "Organizational unit", create: "hub.google.create" },
  entra: { name: "Entra", title: "Microsoft Entra", location: "Office location", create: "hub.entra.create" },
} as const;

export const confirmations = {
  archive: "Google user archived. Hub sessions for this account have ended.",
  unarchive: "Google user unarchived. Check the restored status and assign a Workspace license.",
  move: "Google organizational unit updated.",
  delete: "Entra user deleted. The Hub retains the account history.",
};

const failures = new Map([
  ["placement_changed", "The store mapping changed or the unit could not be verified. Reload and check Locations."],
  ["destination_taken", "Another dealership already uses this destination. Check the path and office."],
  ["sync_unavailable", "Check the directory settings and complete a sync before changing accounts."],
  ["domain_changed", "This domain is no longer available. Refresh stores and check the address."],
  ["provider_denied", "The provider denied access. Check the service account or app permissions."],
  ["provider_rejected", "The provider rejected the request. Check the account, password policy, location and available licenses."],
  ["duplicate_account", "This address is already in use. Search Users for the existing account."],
  ["protected_account", "You can’t archive your own Google account."],
  ["sync_busy", "Directory sync is in progress. Refresh after it finishes."],
  ["last_root", "Another Root must have a verified Google login before you can archive this account."],
  ["stale_accounts", "The account or its store changed. Run directory sync and refresh accounts before trying again."],
]);

export function writeFailure(error: unknown): { kind: "refused" | "stale" | "unknown"; message: string } {
  const code = error instanceof Error ? error.message : "";
  const message = failures.get(code);
  if (!message) return {
    kind: "unknown", message: "The result is unknown. Check the provider and run directory sync before trying again.",
  };
  const stale = ["placement_changed", "domain_changed", "sync_unavailable", "stale_accounts"].includes(code);
  return { kind: stale ? "stale" : "refused", message };
}

export function stores(directory: Directory) {
  const sites = new Map(directory.rooftops.map(item => [item.id, item.name]));
  const mapped = new Map(directory.placements.map(item => [item.dealershipId, item]));
  return directory.dealerships.map(store => ({
    ...store, label: sites.get(store.rooftopId) + " / " + store.name, placement: mapped.get(store.id),
  }));
}

export function destination(provider: Provider, placement: Placement) {
  return provider === "google" ? placement.googlePath : placement.entraOffice;
}

const pair = shape({ googlePath: isText, entraOffice: isText, users: isCount });
const options = shape({ actorId: isUserId, google: array(isText), entra: array(isText), pairs: array(pair) });

export async function placementOptions(session: Session) {
  return decode(options, await sessionRequest(session, "/api/placements"));
}

export async function savePlacement(session: Session, placement: Placement) {
  const result = decode(isPlacement, await sessionRequest(session, "/api/placements", decode(isPlacement, placement)));
  if (result.dealershipId !== placement.dealershipId || result.revision !== placement.revision + 1 ||
      result.googlePath !== placement.googlePath || result.entraOffice !== placement.entraOffice) throw new Error("Invalid placement");
  return result;
}

function target(provider: Provider, placement: Placement) {
  const { dealershipId, revision } = decode(isPlacement, placement);
  if (!revision || !destination(provider, placement)) throw new Error("placement_changed");
  return { dealershipId, placementRevision: revision };
}

const written = shape({ actorId: isUserId, userId: isUserId });

export async function createAccount(session: Session, placement: Placement, account: {
  provider: Provider; domain: string; username: string; givenName: string; familyName: string; password: string;
}) {
  return decode(written, await sessionRequest(session, "/api/accounts", { ...account, ...target(account.provider, placement) }));
}

export type Operation =
  | { kind: "delete"; account: Extract<Account, { provider: "entra" }>; confirmedUpn: string }
  | { kind: "archive" | "unarchive"; account: Extract<Account, { provider: "google" }> }
  | { kind: "move"; account: Extract<Account, { provider: "google" }>; placement: Placement };

export async function changeAccount(session: Session, user: User, operation: Operation) {
  const { account, kind } = operation;
  if (account.userId !== user.id || account.missingSince || !account.lastSeenAt || account.state === "unobserved" ||
      (kind === "delete" && operation.confirmedUpn !== account.upn) ||
      (kind === "unarchive") !== (account.state === "archived") || (kind === "delete") !== (account.provider === "entra")) {
    throw new Error("stale_accounts");
  }
  const result = decode(written, await sessionRequest(session, "/api/account-changes", {
    kind, userId: user.id, revision: user.revision, accountRevision: user.accountRevision, accountId: account.id,
    ...kind === "move" && target(account.provider, operation.placement),
    ...kind === "delete" && { confirmedUpn: operation.confirmedUpn },
  }));
  if (result.userId !== user.id) throw new Error("Unexpected owner");
  return result;
}

export type Submission = { kind: "ready" } | { kind: "pending" } | ReturnType<typeof writeFailure>;
