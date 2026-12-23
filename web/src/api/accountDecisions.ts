import type { Session } from "./access.ts";
import { array, decode, isText, isTime, isUUID, oneOf, shape, type Check, type Decoded } from "./validation.ts";
import {
  checkCatalog, isAccount, isAccountId, isOwner, isRunId, isUser, isUserId, loadPage,
  type Account, type AccountId, type Owner, type Page, type User,
} from "./directory.ts";
import { sessionRequest } from "./request.ts";

export const reasonLabels = {
  exact: "Same address", alias: "Matching alias", upn: "Matching UPN", localPart: "Same local part",
  name: "Matching name", multiple: "Multiple matches", existingOwners: "Different owners",
  grants: "Destination has grants", reusedAddress: "Reused address",
};
type Reason = keyof typeof reasonLabels;
const reasons = Object.keys(reasonLabels);
const isReason = (value: unknown): value is Reason => typeof value === "string" && Object.hasOwn(reasonLabels, value);
const candidate = shape({ user: isUser, account: isAccount, reasons: array(isReason) });
type Candidate = Decoded<typeof candidate>;

function isCandidate(value: unknown): value is Candidate {
  if (!candidate(value) || value.user.id !== value.account.userId) return false;
  const entries = value.reasons;
  const order = entries.map(reason => reasons.indexOf(reason));
  return entries.includes("existingOwners") && order[0] < reasons.indexOf("multiple") &&
    order.every((rank, index) => index === 0 || rank > order[index - 1]) &&
    (!entries.includes("reusedAddress") || entries.includes("exact"));
}

export async function loadMatches(session: Session, source: Account, page: number): Promise<Page<Candidate>> {
  const path = "/api/accounts/" + decode(isAccountId, source.id) + "/matches";
  const result = await loadPage(session, path, page, isCandidate);
  for (const { user, account } of result.items) {
    if (user.id === source.userId || account.id === source.id) throw new Error("Unexpected match");
    checkCatalog(user, session.catalog);
  }
  return result;
}

const nil = (value: unknown): value is null => value === null;
const event = { id: isUUID, occurredAt: isTime, accountId: isAccountId };
const imported = { runId: isRunId, actorId: nil, actorName: nil };
const manual = { runId: nil, actorId: isUserId, actorName: isText };
const discovery = { kind: oneOf("discovered"), otherAccountId: nil, fromUserId: nil, toUserId: isUserId };
const move = { fromUserId: isUserId, toUserId: isUserId };
const unchanged = { fromUserId: nil, toUserId: nil };
const events = [
  shape({ ...event, ...discovery, ...imported }),
  shape({ ...event, ...discovery, ...manual }),
  shape({ ...event, ...imported, kind: oneOf("autoLinked"), otherAccountId: isAccountId, fromUserId: nil, toUserId: isUserId }),
  shape({ ...event, ...move, ...manual, kind: oneOf("linked"), otherAccountId: isAccountId }),
  shape({ ...event, ...move, ...manual, kind: oneOf("split"), otherAccountId: nil }),
  shape({ ...event, ...unchanged, ...manual, kind: oneOf("separated"), otherAccountId: isAccountId }),
  shape({ ...event, ...unchanged, ...imported, kind: oneOf("missing", "returned"), otherAccountId: nil }),
  shape({ ...event, ...unchanged, ...manual, kind: oneOf("created", "deleted", "archived", "unarchived", "moved"), otherAccountId: nil }),
];
export type AccountEvent = Decoded<typeof events[number]>;
const eventShape: Check<AccountEvent> = (value): value is AccountEvent => events.some(check => check(value));

export function isAccountEvent(value: unknown): value is AccountEvent {
  return eventShape(value) && value.accountId !== value.otherAccountId &&
    (value.fromUserId === null || value.fromUserId !== value.toUserId) &&
    (value.kind !== "discovered" || value.actorId === null || value.actorId === value.toUserId);
}

export async function loadHistory(session: Session, id: AccountId, page: number): Promise<Page<AccountEvent>> {
  const path = "/api/accounts/" + decode(isAccountId, id) + "/history";
  const result = await loadPage(session, path, page, isAccountEvent);
  if (result.items.some(item => item.accountId !== id && item.otherAccountId !== id)) throw new Error("Unexpected history");
  return result;
}

const selected = { accountId: isAccountId, source: isOwner };
const split = shape({ ...selected, kind: oneOf("split") });
const pair = shape({ ...selected, kind: oneOf("link", "separate"), otherAccountId: isAccountId, target: isOwner });
type AccountDecision = Decoded<typeof split | typeof pair>;
const result = shape({ actorId: isUserId, userId: isUserId });
type DecisionResult = Decoded<typeof result>;

export type Selection = { user: User; account: Account };
export type Proposal =
  | { kind: "split"; source: Selection }
  | { kind: "link" | "separate"; source: Selection; target: Selection };

function owner({ user, account }: Selection): Owner {
  if (account.userId !== user.id) throw new Error("stale_accounts");
  return { userId: user.id, revision: user.revision, accountRevision: user.accountRevision };
}

export function decisionFor(proposal: Proposal): AccountDecision {
  const source = { accountId: proposal.source.account.id, source: owner(proposal.source) };
  if (proposal.kind === "split") return { ...source, kind: "split" };
  return { ...source, kind: proposal.kind, otherAccountId: proposal.target.account.id, target: owner(proposal.target) };
}

function isDecision(value: unknown): value is AccountDecision {
  return split(value) || (pair(value) && value.accountId !== value.otherAccountId && value.source.userId !== value.target.userId);
}

export async function decideAccount(session: Session, decision: AccountDecision): Promise<DecisionResult> {
  const body = decode(isDecision, decision);
  const saved = decode(result, await sessionRequest(session, "/api/account-decisions", body));
  const valid = body.kind === "split"
    ? saved.userId !== body.source.userId
    : saved.userId === (body.kind === "link" ? body.target.userId : body.source.userId);
  if (!valid) throw new Error("Unexpected owner");
  return saved;
}
