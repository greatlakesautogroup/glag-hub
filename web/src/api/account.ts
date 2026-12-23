import type { Action } from "./actions.ts";
import { array, isText, isTime, record, shape, type Decoded } from "./validation.ts";
import { isUserId } from "./directory.ts";
import { isScopeKey, type ScopeKey } from "./grants.ts";
import { request } from "./request.ts";

const actionList = array(isText);
function isActions(value: unknown): value is Partial<Record<ScopeKey, Action[]>> {
  return record(value) &&
    Object.entries(value).every(([key, actions]) => isScopeKey(key) && actionList(actions));
}

const isProfile = shape({
  id: isUserId, name: isText, email: isText, domain: isText,
  picture: (value): value is string => typeof value === "string",
  joinedAt: isTime, signedInAt: isTime, expiresAt: isTime, actions: isActions,
});
export type Profile = Decoded<typeof isProfile>;

export type Account =
  | { status: "checking" | "unavailable" | "offline" | "signingOut" | "logoutFailed" }
  | { status: "guest"; message?: string }
  | { status: "signedIn"; profile: Profile };

const messages = new Map([
  ["expired", "This sign-in link expired. Please try again."],
  ["cancelled", "Google sign-in was cancelled."],
  ["workspace", "Choose your Great Lakes work account to sign in."],
  ["unavailable", "We couldn’t start your session. Please try again."],
  ["signin", "Google couldn’t confirm your account. Please try again."],
]);

export function loginNotice(search: string) {
  return messages.get(new URLSearchParams(search).get("error") ?? "");
}

export async function loadAccount(signal: AbortSignal, message?: string): Promise<Account> {
  const response = await request("/api/me", { signal });
  if (response.status === 401) return { status: "guest", message };
  if (!response.ok) throw new Error("Profile request failed");
  const profile: unknown = await response.json();
  if (!isProfile(profile)) throw new Error("Invalid profile");
  return { status: "signedIn", profile };
}

export async function logout() {
  const response = await request("/api/logout", { method: "POST" });
  if (response.status !== 204) throw new Error("Sign out failed");
}
