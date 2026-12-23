import { expect, test, type Page } from "@playwright/test";
import { colleague, directory, fits, mockUsers, profile, root, userPage, type FixtureUser } from "./directory-fixtures.ts";

const access = ["hub.access.view", "hub.accounts.manage"];
const transfers = [...access, "hub.grants.replace"];
const other = {
  ...colleague, id: "a37c9fe5-80bd-4ea9-a6aa-5545cf1f91e6", name: "Jordan Guest", googleCount: 0, entraCount: 1,
};
const guest = {
  ...other, id: "9382ec31-288b-404e-88f5-264cde59d320", name: "Jordan Visitor",
};

function google(user: FixtureUser) {
  return {
    id: "12d4e230" + user.id.slice(8), userId: user.id, provider: "google",
    displayName: user.name + " Workspace", email: user.email, state: "active",
    location: null, lastSeenAt: profile.joinedAt, missingSince: null, verifiedForLogin: true,
  };
}

function entra(user: FixtureUser) {
  return {
    ...google(user), id: "f6069237" + user.id.slice(8), provider: "entra", displayName: user.name + " Entra",
    upn: user.name.replace(" ", "") + "@tenant.example.test", userType: "Guest", verifiedForLogin: false,
  };
}

type FixtureAccount = ReturnType<typeof google> | ReturnType<typeof entra>;
const workspace = google(colleague);
const admin = google(root);
const first = entra(other);
const second = entra(guest);

function owner(user: FixtureUser) {
  return { userId: user.id, revision: user.revision, accountRevision: user.accountRevision };
}

function button(page: Page, name: string) {
  return page.getByRole("button", { name, exact: true });
}

async function pages<T>(page: Page, path: string, items: T[]) {
  await page.route(url => url.pathname === "/api/" + path, route => {
    const query = new URL(route.request().url()).searchParams;
    return route.fulfill({ json: userPage(items, Number(query.get("page") ?? 1)) });
  });
}

async function directoryState(page: Page, users: FixtureUser[], accounts: FixtureAccount[]) {
  await mockUsers(page, users);
  for (const user of users) {
    await pages(page, `users/${user.id}/accounts`, accounts.filter(account => account.userId === user.id));
  }
}

async function review(page: Page, account: FixtureAccount, actions = transfers) {
  await page.route("**/api/me", route => route.fulfill({ json: { ...profile, actions: { global: actions } } }));
  await page.route("**/api/access", route => route.fulfill({ json: directory }));
  await page.goto(`/#/users/${account.userId}/accounts`);
  await button(page, "Review " + account.displayName).press("Enter");
}

const decisionPath = "**/api/account-decisions";

function decisions(page: Page) {
  return page.requests().then(requests => requests.filter(r => r.url().endsWith("/api/account-decisions"))
    .map(r => r.postDataJSON()));
}

test("resolve a triple one account at a time and keep the remaining suggestion separate", async ({ page }) => {
  const reasons = ["exact", "localPart", "multiple", "existingOwners"];
  await directoryState(page, [other, colleague, guest], [first, workspace, second]);
  await pages(page, `accounts/${first.id}/matches`, [
    { user: colleague, account: workspace, reasons }, { user: guest, account: second, reasons },
  ]);
  await review(page, first);
  await expect(page.getByText("Multiple matches", { exact: true })).toHaveCount(2);
  await button(page, "Link to " + workspace.displayName).click();
  const paired = { ...colleague, entraCount: 1, accountRevision: 2 };
  await directoryState(page, [paired, guest], [workspace, { ...first, userId: paired.id }, second]);
  await page.route(decisionPath, route => route.fulfill({ json: { actorId: root.id, userId: paired.id } }));
  await button(page, "Confirm link").click();
  await expect(page).toHaveURL(`/#/users/${paired.id}/accounts`);
  await expect(page.getByRole("heading", { name: first.displayName })).toBeVisible();
  await pages(page, `accounts/${workspace.id}/matches`, [{ user: guest, account: second, reasons }]);
  await button(page, "Review " + workspace.displayName).click();
  await button(page, "Keep separate from " + second.displayName).click();
  await pages(page, `accounts/${workspace.id}/matches`, []);
  await directoryState(page, [{ ...paired, accountRevision: 3 }, guest], [workspace, { ...first, userId: paired.id }, second]);
  await button(page, "Confirm separation").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await button(page, "Review " + workspace.displayName).click();
  await expect(page.getByRole("button", { name: /^Keep separate from/ })).toHaveCount(0);
  expect(await decisions(page)).toEqual([
    { kind: "link", accountId: first.id, source: owner(other), otherAccountId: workspace.id, target: owner(colleague), expectedActorId: root.id },
    { kind: "separate", accountId: workspace.id, source: owner(paired), otherAccountId: second.id, target: owner(guest), expectedActorId: root.id },
  ]);
});

for (const width of [320, 390, 768, 1024, 1440]) {
  test(`manual Google link shows Root access and retirement before keyboard confirmation at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    await directoryState(page, [colleague, root], [workspace, admin]);
    await pages(page, `accounts/${workspace.id}/matches`, []);
    await review(page, workspace);
    await button(page, "Find account").press("Enter");
    await page.getByRole("textbox", { name: "Search users" }).fill(root.name);
    await button(page, "Show accounts for " + root.name).press("Enter");
    const link = button(page, "Link to " + admin.displayName);
    await link.press("Enter");
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText(root.email);
    await expect(dialog).toContainText(colleague.email);
    await expect(dialog).toContainText(/Root/);
    await expect(dialog).toContainText(/retir/i);
    await expect(dialog).toContainText(/sign.in/i);
    await fits(page);
    expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
    await dialog.getByRole("button", { name: "Cancel" }).press("Enter");
    await expect(dialog).toHaveCount(0);
    expect(await decisions(page)).toEqual([]);
    await link.press("Enter");
    await directoryState(page, [{ ...root, googleCount: 2, accountRevision: 2 }], [admin, { ...workspace, userId: root.id }]);
    await page.route(decisionPath, route => route.fulfill({ json: { actorId: root.id, userId: root.id } }));
    const refreshed = page.waitForResponse("**/api/me");
    await button(page, "Confirm link").press("Enter");
    await refreshed;
    await expect(page).toHaveURL(`/#/users/${root.id}/accounts`);
    await expect(page.getByRole("heading", { name: workspace.displayName })).toBeVisible();
    expect(await decisions(page)).toEqual([{
      kind: "link", expectedActorId: root.id, accountId: workspace.id, source: owner(colleague),
      otherAccountId: admin.id, target: owner(root),
    }]);
  });
}

test("split to a new owner with no grants", async ({ page }) => {
  const source = { ...root, entraCount: 1 };
  const account = { ...first, userId: source.id };
  await directoryState(page, [source], [admin, account]);
  await pages(page, `accounts/${account.id}/matches`, []);
  await review(page, account);
  await button(page, "Split account").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText(/no grants/i);
  await expect(dialog).toContainText(/Root/);
  const target = { ...other, name: account.displayName };
  await directoryState(page, [root, target], [admin, first]);
  await page.route(decisionPath, route => route.fulfill({ json: { actorId: root.id, userId: target.id } }));
  await button(page, "Confirm split").click();
  await expect(page).toHaveURL(`/#/users/${target.id}/accounts`);
  await expect(page.getByRole("heading", { name: target.name, level: 1 })).toBeVisible();
  expect(await decisions(page)).toEqual([{
    kind: "split", accountId: account.id, source: owner(source), expectedActorId: root.id,
  }]);
});

for (const reset of ["revoked session", "new sign-in"]) {
  test(`moving a Google account rechecks the profile and discards review on ${reset}`, async ({ page }) => {
    const source = { ...root, googleCount: 2 };
    await directoryState(page, [source], [admin, { ...workspace, userId: root.id }]);
    await pages(page, `accounts/${admin.id}/matches`, []);
    await review(page, admin);
    await button(page, "Split account").click();
    const revoked = reset === "revoked session";
    const next = { ...profile, signedInAt: new Date(Date.parse(profile.signedInAt) + 1000).toISOString(), actions: { global: transfers } };
    await page.route("**/api/me", route => route.fulfill(revoked ? { status: 401 } : { json: next }));
    await page.route(decisionPath, route => route.fulfill({ json: { actorId: root.id, userId: colleague.id } }));
    await button(page, "Confirm split").click();
    await expect(page.getByRole("heading", { name: revoked ? "Employee sign-in" : profile.name, level: 1 })).toBeVisible();
    await expect(page.getByText(workspace.displayName)).toHaveCount(0);
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(await decisions(page)).toHaveLength(1);
  });
}

for (const [error, message] of [
  ["source_grants", /still has grants/i],
  ["last_root", /at least one Root/],
  ["stale_accounts", /Accounts or grants changed/],
  ["transport", /confirm the decision/],
] as const) {
  test(`${error} reloads the owner before another decision`, async ({ page }) => {
    const lastRoot = error === "last_root";
    const source = lastRoot ? { ...root, entraCount: 1 } : colleague;
    const account = lastRoot ? admin : workspace;
    const accounts = lastRoot ? [account, entra(root)] : [account];
    await directoryState(page, [source, other], [...accounts, first]);
    await pages(page, `accounts/${account.id}/matches`, [
      { user: other, account: first, reasons: ["name", "existingOwners"] },
    ]);
    await review(page, account);
    await button(page, "Link to " + first.displayName).click();
    const updated = { ...source, name: "Updated owner", accountRevision: 3 };
    await directoryState(page, [updated, other], [...accounts, first]);
    await page.route(decisionPath, route => error === "transport"
      ? route.abort() : route.fulfill({ status: 409, json: { error } }));
    await button(page, "Confirm link").click();
    await expect(page.getByText(message)).toBeVisible();
    await expect(page.getByRole("heading", { name: updated.name })).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(await decisions(page)).toHaveLength(1);
    await button(page, "Review " + account.displayName).click();
    await button(page, "Keep separate from " + first.displayName).click();
    await page.route(decisionPath, route => route.fulfill({ json: { actorId: root.id, userId: source.id } }));
    await button(page, "Confirm separation").click();
    await expect(page.getByText("Accounts kept separate.")).toBeVisible();
    expect(await decisions(page)).toHaveLength(2);
    expect((await decisions(page))[1].source).toEqual(owner(updated));
  });
}

for (const change of ["refresh", "offline", "lost authority"]) {
  test(`${change} discards pending review and confirmation`, async ({ page, context }) => {
    await directoryState(page, [colleague, other], [workspace, first]);
    await pages(page, `accounts/${first.id}/matches`, [
      { user: colleague, account: workspace, reasons: ["exact", "localPart", "existingOwners"] },
    ]);
    await review(page, first);
    await button(page, "Link to " + workspace.displayName).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    if (change === "refresh") {
      await directoryState(page, [{ ...other, name: "Updated owner", accountRevision: 4 }], [first]);
      await dialog.getByRole("button", { name: "Refresh accounts" }).click();
      await expect(page.getByRole("heading", { name: "Updated owner" })).toBeVisible();
    } else if (change === "offline") {
      await context.setOffline(true);
      await expect(page.getByText("You’re offline")).toBeVisible();
    } else {
      await page.route("**/api/me", route => route.fulfill({ json: profile }));
      await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
      await expect(page.getByRole("button", { name: /^Review / })).toHaveCount(0);
    }
    await expect(dialog).toHaveCount(0);
    await expect(page.getByText(workspace.displayName)).toHaveCount(0);
    expect(await decisions(page)).toEqual([]);
    const stored = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]));
    for (const value of [first.id, workspace.id, colleague.email, root.id]) expect(stored).not.toContain(value);
  });
}

test("manage alone permits separation and paged history without transfers", async ({ page }) => {
  const user = { ...colleague, entraCount: 1 };
  const rows = Array.from({ length: 11 }, (_, n) => {
    const person = { ...other, id: "f306fe05-2222-4ec2-9123-" + String(n).padStart(12, "0"), name: "Match " + n };
    return { user: person, account: entra(person), reasons: ["alias", "multiple", "existingOwners"] };
  });
  const history = rows.map(({ account }, i) => ({
    id: "fc9eb84e-2bc2-4a89-9557-" + String(i).padStart(12, "0"), occurredAt: profile.joinedAt,
    accountId: account.id, otherAccountId: workspace.id, fromUserId: null, toUserId: null,
    actorId: root.id, actorName: root.name, runId: null, kind: "separated",
  }));
  await directoryState(page, [user], [workspace, entra(user)]);
  await pages(page, `accounts/${workspace.id}/matches`, rows);
  await pages(page, `accounts/${workspace.id}/history`, history);
  await review(page, workspace, access);
  await expect(button(page, "Keep separate from Match 0 Entra")).toBeVisible();
  await expect(page.getByRole("button", { name: /^(Link to|Split account)/ })).toHaveCount(0);
  await button(page, "Next page").click();
  await expect(button(page, "Keep separate from Match 10 Entra")).toBeVisible();
  await button(page, "History").click();
  await expect(page.getByText("Kept separate", { exact: true })).toHaveCount(10);
  await expect(page.getByText(/^By Alex Lake/)).toHaveCount(10);
  await button(page, "Next page").click();
  await expect(page.getByText("Kept separate", { exact: true })).toHaveCount(1);
  expect(await decisions(page)).toEqual([]);
});

test("a 403 on confirmation refreshes the profile and removes account authority", async ({ page }) => {
  await directoryState(page, [colleague, other], [workspace, first]);
  await pages(page, `accounts/${first.id}/matches`, [
    { user: colleague, account: workspace, reasons: ["alias", "existingOwners"] },
  ]);
  await review(page, first, access);
  await button(page, "Keep separate from " + workspace.displayName).click();
  await page.route("**/api/me", route => route.fulfill({ json: { ...profile, actions: {} } }));
  await page.route(decisionPath, route => route.fulfill({ status: 403 }));
  await button(page, "Confirm separation").click();
  await expect(page.getByRole("heading", { name: profile.name })).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText(first.displayName)).toHaveCount(0);
  expect(await decisions(page)).toHaveLength(1);
});
