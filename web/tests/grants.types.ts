import type { Action } from "../src/api/actions.ts";
import type { Profile } from "../src/api/account.ts";
import type { Scope } from "../src/api/grants.ts";

type Reject<T extends false> = T;

export type InvalidScopes = [
  Reject<{ kind: "global"; id: string } extends Scope ? true : false>,
  Reject<{ kind: "corporate"; id: string } extends Scope ? true : false>,
  Reject<{ kind: "dealership" } extends Scope ? true : false>,
  Reject<{ kind: "rooftop" } extends Scope ? true : false>,
];

export type InvalidAction = Reject<"hub.access.manage" extends Action ? true : false>;

type ScopeKey = keyof Profile["actions"];
export type InvalidScopeKeys = [
  Reject<"globla" extends ScopeKey ? true : false>,
  Reject<"corporate/A" extends ScopeKey ? true : false>,
  Reject<"global/A" extends ScopeKey ? true : false>,
  Reject<"rooftop" extends ScopeKey ? true : false>,
  Reject<"dealership" extends ScopeKey ? true : false>,
];
