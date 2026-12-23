import { test, expect, type Page } from "@playwright/test";
import { colleague, directory, fits, mockUsers, nav, profile, root } from "./directory-fixtures.ts";

const syncURL = "**/api/directory-sync";
const operator = { ...profile, actions: { global: ["hub.access.view", "hub.directory.sync"] } };
const idle = {
  actorId: root.id, mode: "enabled", nextDueAt: "2026-12-02T10:00:00Z", current: null, latest: null,
  lastSuccessAt: null, usableRoots: 1,
};
const queued = {
  id: "00000000-0000-4000-8000-000000000112", trigger: "manual", state: "queued",
  queuedAt: "2026-12-01T10:00:00Z", startedAt: null, finishedAt: null, errorCode: null, counts: null,
};
const running = { ...queued, state: "running", startedAt: "2026-12-01T10:00:02Z" };
const completed = {
  ...running, state: "succeeded", finishedAt: "2026-12-01T10:00:30Z",
  counts: { google: 350, entra: 220, usersCreated: 12, autoLinked: 4, newlyMissing: 2, reviewUsers: 6 },
};
const success = { ...idle, latest: completed, lastSuccessAt: completed.finishedAt };
const accepted = { status: 202, json: { actorId: root.id, run: queued } };

function panel(page: Page) {
  return page.getByRole("region", { name: "Directory sync" });
}

function syncNow(page: Page) {
  return panel(page).getByRole("button", { name: "Sync now" });
}

test.beforeEach(async ({ page }) => {
  await page.clock.install();
  await page.route("**/api/me", route => route.fulfill({ json: operator }));
  await page.route("**/api/access", route => route.fulfill({ json: directory }));
  await mockUsers(page, [root, colleague]);
});

for (const width of [320, 390, 768, 1024, 1440]) {
  test(`sync counts and keyboard submission at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const pending = Promise.withResolvers<void>();
    let submissions = 0;
    await page.route(syncURL, async route => {
      if (route.request().method() === "GET") return route.fulfill({ json: {
        ...success, latest: { ...completed, id: "00000000-0000-4000-8000-000000000111" }, usableRoots: 0,
      } });
      expect(route.request().method()).toBe("POST");
      expect(route.request().postDataJSON()).toEqual({ expectedActorId: root.id });
      submissions++;
      await pending.promise;
      await route.fulfill(accepted);
    });
    await page.goto("/#/users");
    const sync = panel(page);
    await expect(sync.getByText("No usable Root accounts remain.")).toBeVisible();
    await expect(sync.getByText("350", { exact: true })).toBeVisible();
    await expect(sync.getByText("220", { exact: true })).toBeVisible();
    await expect(sync.getByText("Last success")).toBeVisible();
    await expect(sync.getByText("Next sync")).toBeVisible();
    await fits(page);
    const button = syncNow(page);
    await button.focus();
    await expect(button).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(button).toBeDisabled();
    await page.keyboard.press("Enter");
    await button.evaluate(element => { if (element instanceof HTMLButtonElement) element.click(); });
    pending.resolve();
    await expect(sync.getByRole("status")).toContainText("Queued");
    await expect(button).toBeDisabled();
    expect(submissions).toBe(1);
    await fits(page);
  });
}

test("queued and running runs poll every five seconds and reload the filtered page once", async ({ page }) => {
  const people = Array.from({ length: 11 }, (_, i) => ({
    ...colleague, id: `00000000-0000-4000-8000-${String(i).padStart(12, "0")}`, name: `Jordan ${i}`,
  }));
  await mockUsers(page, [root, ...people]);
  let reads = 0;
  await page.route(syncURL, route => {
    if (route.request().method() === "POST") return route.fulfill(accepted);
    reads++;
    return route.fulfill({ json: reads === 1 ? idle : reads === 2 ? { ...idle, current: running } : success });
  });
  await page.goto("/#/users");
  await expect(syncNow(page)).toBeEnabled();
  await page.clock.fastForward(30_000);
  expect(reads).toBe(1);
  const search = page.getByLabel("Filter by name or email");
  await search.fill("Jordan");
  await page.getByRole("button", { name: "Next page" }).click();
  await expect(page.getByText("Jordan 10", { exact: true })).toBeVisible();
  await syncNow(page).click();
  await expect(panel(page).getByRole("status")).toContainText("Queued");
  await page.clock.fastForward(5_000);
  await expect(panel(page).getByRole("status")).toContainText("Running");
  await mockUsers(page, people.map(user => ({ ...user, name: user.name + " updated" })));
  await page.clock.fastForward(5_000);
  await expect(panel(page).getByText("350", { exact: true })).toBeVisible();
  await expect(page.getByText("Jordan 10 updated")).toBeVisible();
  await expect(search).toHaveValue("Jordan");
  await expect(syncNow(page)).toBeEnabled();
  await page.clock.fastForward(30_000);
  expect(reads).toBe(3);
  expect((await page.requests()).filter(request => request.url().endsWith("/api/users?q=Jordan&page=2"))).toHaveLength(2);
});

test("busy and failed status checks require fresh status before another submission", async ({ page }) => {
  const failed = { ...running, state: "failed", errorCode: "timeout", finishedAt: completed.finishedAt };
  let reads = 0;
  await page.route(syncURL, route => {
    if (route.request().method() === "POST") return route.fulfill({ status: 409, json: { error: "sync_busy" } });
    reads++;
    if (reads === 3) return route.fulfill({ status: 503 });
    return route.fulfill({ json: reads === 1 ? idle : reads === 2 ? { ...idle, current: running } : { ...idle, latest: failed } });
  });
  await page.goto("/#/users");
  await syncNow(page).click();
  await expect(panel(page).getByText("A sync is already in progress.")).toBeVisible();
  await expect(syncNow(page)).toBeDisabled();
  await page.clock.fastForward(5_000);
  await expect(panel(page).getByText("Couldn’t refresh sync status.")).toBeVisible();
  await page.clock.fastForward(30_000);
  expect(reads).toBe(3);
  await panel(page).getByRole("button", { name: "Check status" }).click();
  await expect(panel(page).getByText("Last sync failed. The run timed out.")).toBeVisible();
  await expect(syncNow(page)).toBeEnabled();
});

for (const [mode, label] of [["configuration", "Configuration required"], ["disabled", "Disabled"]]) {
  test(`${mode} mode disables manual sync and hides the schedule`, async ({ page }) => {
    await page.route(syncURL, route => route.fulfill({ json: { ...idle, mode, nextDueAt: null } }));
    await page.goto("/#/users");
    await expect(panel(page).getByText(label)).toBeVisible();
    await expect(panel(page).getByText("Next sync")).toHaveCount(0);
    await expect(syncNow(page)).toBeDisabled();
  });
}

test("active status polling stops after twelve minutes", async ({ page }) => {
  let reads = 0;
  await page.route(syncURL, route => {
    reads++;
    return route.fulfill({ json: { ...idle, current: running } });
  });
  await page.goto("/#/users");
  await expect(panel(page).getByRole("status")).toContainText("Running");
  await page.clock.fastForward(12 * 60_000);
  await expect(panel(page).getByText("Status checks paused after 12 minutes.")).toBeVisible();
  const stopped = reads;
  await page.clock.fastForward(60_000);
  expect(reads).toBe(stopped);
});

test("a new session or a viewer without global sync access makes no further sync requests", async ({ page }) => {
  let reads = 0;
  await page.route(syncURL, route => {
    reads++;
    return route.fulfill({ json: { ...idle, current: running } });
  });
  await page.goto("/#/users");
  await expect(panel(page).getByRole("status")).toContainText("Running");
  const viewer = { ...profile, actions: { global: ["hub.access.view"], corporate: ["hub.directory.sync"] } };
  await page.route("**/api/me", route => route.fulfill({ json: viewer }));
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await expect(panel(page)).toHaveCount(0);
  await nav(page, "Users").click();
  await expect(page.getByText(colleague.email)).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
  await page.clock.fastForward(30_000);
  expect(reads).toBe(1);
  const stored = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]));
  expect(stored).not.toContain(running.id);
  expect(stored).not.toContain(root.id);
});

test("a mismatched status actor discards the response and rechecks the profile", async ({ page }) => {
  await page.route(syncURL, route => route.fulfill({ json: { ...success, actorId: colleague.id } }));
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/me", route => route.fulfill({ json: operator }), { times: 1 });
  await page.goto("/#/users");
  await expect(nav(page, "Profile")).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("heading", { name: profile.name })).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
});
