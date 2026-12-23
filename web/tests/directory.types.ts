import type { Account, AccountId, loadAccounts, loadUser, Owner, RunId, User, UserId } from "../src/api/directory.ts";

type Reject<T extends false> = T;
type Accepts<T, Value> = Value extends T ? true : false;

export type InvalidIdentifiers = [
  Reject<Accepts<UserId, AccountId>>,
  Reject<Accepts<UserId, RunId>>,
  Reject<Accepts<RunId, AccountId>>,
  Reject<Accepts<AccountId, UserId>>,
  Reject<Accepts<User["id"], Account["id"]>>,
  Reject<Accepts<Owner["userId"], AccountId>>,
  Reject<Accepts<Parameters<typeof loadUser>[1], AccountId>>,
  Reject<Accepts<Parameters<typeof loadAccounts>[1], AccountId>>,
  Reject<Accepts<Parameters<typeof loadUser>[1], string>>,
];

export type InvalidProviders = [
  Reject<Accepts<Extract<Account, { provider: "google" }>["state"], "disabled">>,
  Reject<Accepts<Extract<Account, { provider: "google" }>["email"], null>>,
  Reject<Accepts<Extract<Account, { provider: "entra" }>["verifiedForLogin"], true>>,
];
