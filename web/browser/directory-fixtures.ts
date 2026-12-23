import { expect, type Page } from "@playwright/test";
import catalog from "../../api/actions.json" with { type: "json" };
import type { User } from "../src/api/directory.ts";

export type FixtureUser = Omit<User, "id" | "email"> & { id: string; email: string | null };

export function employee() {
  return {
    name: "Alex Lake",
    email: "alex.lake.very.long.store.account.name@example.test",
    domain: "example.test",
    picture: "",
    joinedAt: "2025-01-01T00:00:00Z",
    signedInAt: new Date().toISOString(),
    expiresAt: new Date(Date.now() + 28_800_000).toISOString(),
    id: "d71ef08e-6e47-44cc-9dc3-76f63d7dd4b1",
    actions: {},
  };
}

export const profile = {
  ...employee(),
  actions: { global: ["hub.access.view", "hub.grants.replace", "hub.rooftops.create", "hub.dealerships.create"] },
};
const membership = { statuses: [], storeIds: [], principal: null, accountRevision: 1, googleCount: 1, entraCount: 0, missingCount: 0, needsReview: false };
export const root = {
  ...membership,
  id: profile.id,
  name: profile.name, email: profile.email, revision: 1,
  grants: [{ role: "root", scope: { kind: "global" } }],
} satisfies FixtureUser;
export const colleague = {
  ...membership,
  id: "042623d0-404e-49ef-bb02-89b93a1b18c4",
  name: "Jordan Stone", email: "jordan@example.test", revision: 0, grants: [],
} satisfies FixtureUser;
export const directory = {
  actorId: root.id, rooftops: [], dealerships: [], placements: [], domains: null,
  roles: [
    ...catalog.roles.map(role => role.code === "root" ? { ...role, actions: profile.actions.global } : role),
    { code: "runner", label: "Runner", department: "Parts", actions: [], scopes: ["dealership"] },
  ],
};

export function nav(page: Page, name: "Users" | "Profile" | "Locations") {
  return page.getByRole("navigation", { name: "Main" }).getByRole("link", { name });
}

export function userPage<T>(items: T[], number: number, size = 10) {
  return { actorId: root.id, page: number, total: items.length, items: items.slice((number - 1) * size, number * size) };
}

export async function mockUsers(page: Page, people: FixtureUser[]) {
  await page.route(/\/api\/users(?:\?|$)/, route => {
    expect(route.request().method()).toBe("GET");
    const query = new URL(route.request().url()).searchParams;
    const search = query.get("q")?.trim().toLowerCase() ?? "";
    const role = query.get("role");
    const provider = query.get("provider");
    const matches = people.filter(user => {
      if (query.has("store") && !user.storeIds.includes(query.get("store") ?? "")) return false;
      const status = query.get("state");
      if (status === "missing" && !user.missingCount) return false;
      if (status === "active" && user.statuses.reduce((sum, item) => sum + item.count, user.missingCount) === user.googleCount + user.entraCount) return false;
      if (status && status !== "active" && status !== "missing" && !user.statuses.some(item => item.state === status)) return false;
      if (query.has("review") && !user.needsReview) return false;
      if ((provider === "google" || provider === "both") && !user.googleCount) return false;
      if ((provider === "entra" || provider === "both") && !user.entraCount) return false;
      if (role === "none" ? user.grants.length : role && !user.grants.some(grant => role === `role:${grant.role}`)) return false;
      return [user.name, user.email].some(value => value?.toLowerCase().includes(search));
    });
    return route.fulfill({ json: userPage(matches, Number(query.get("page") ?? 1), Number(query.get("size") ?? 10)) });
  });
  await page.route(/\/api\/users\/[\da-f-]+$/i, route => {
    const user = people.find(person => route.request().url().endsWith("/" + person.id));
    if (!user) return route.fulfill({ status: 404 });
    return route.fulfill({ json: {
      actorId: root.id, user, createdAt: profile.joinedAt, firstSignedInAt: user.id === root.id ? profile.joinedAt : null,
    } });
  });
}

export async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
}
