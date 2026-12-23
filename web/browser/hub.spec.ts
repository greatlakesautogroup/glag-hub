import { test, expect, type Page, type Route } from "@playwright/test";
import type { Grant } from "../src/api/grants.ts";
import {
  colleague, directory, employee, fits, mockUsers, nav, profile, root, userPage, type FixtureUser,
} from "./directory-fixtures.ts";

const rooftop = { id: "cbd8dd61-6f7a-4da1-8e4f-e28bf971248b", name: "Findlay" };
const dealership = { id: "20f959e3-6944-466f-bca2-c3e33adea246", rooftopId: rooftop.id, name: "Toyota" };
const siteDirectory = { ...directory, rooftops: [rooftop], dealerships: [dealership] };
const corporateIT: Grant = { role: "it", scope: { kind: "corporate" } };

function permissions(page: Page, user: FixtureUser) {
  return page.getByRole("link", { name: `Permissions for ${user.name}`, exact: true });
}

test.beforeEach(async ({ page }) => mockUsers(page, [root, colleague]));

async function openDirectory(page: Page, data: object = directory, people?: FixtureUser[]) {
  if (people) await mockUsers(page, people);
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/access", route => route.fulfill({ json: data }));
  await page.goto("/");
  await nav(page, "Users").click();
}

function grant(page: Page, number = 1) {
  return page.getByRole("group", { name: `Grant ${number}`, exact: true });
}

function save(page: Page) {
  return page.getByRole("button", { name: "Save grants" });
}

async function draftGrant(page: Page) {
  await permissions(page, colleague).click();
  await page.getByRole("button", { name: "Add grant" }).click();
  await grant(page).getByLabel("Role").selectOption("it");
  await expect(grant(page).getByLabel("Scope")).toHaveValue("corporate");
}

function expectWrite(route: Route, target: FixtureUser, after: Grant[]) {
  const request = route.request();
  expect(request.method()).toBe("PUT");
  expect(request.headers()["content-type"]).toBe("application/json");
  expect(request.postDataJSON()).toEqual({
    expectedActorId: root.id, userId: target.id, revision: target.revision, accountRevision: target.accountRevision, after,
  });
}

async function expectEditorCleared(page: Page) {
  await expect(page.getByText(colleague.email)).toHaveCount(0);
  await expect(permissions(page, colleague)).toHaveCount(0);
  await expect(grant(page)).toHaveCount(0);
  await expect(save(page)).toHaveCount(0);
  const stored = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]));
  for (const value of [colleague.email, colleague.id, root.id, "it_director"]) expect(stored).not.toContain(value);
}

async function ignoreAccessAbort(page: Page) {
  await page.addInitScript(() => {
    const fetch = window.fetch;
    window.fetch = (url, options) => url === "/api/access" || String(url).startsWith("/api/users")
      ? fetch(url, { ...options, signal: undefined })
      : fetch(url, options);
  });
}

for (const [width, height, showDealership] of [
  [320, 640, false], [390, 844, false], [768, 1024, false],
  [1024, 1366, false], [1024, 768, true], [1440, 900, true],
] as const) {
  test(`sign-in and profile at ${width}x${height}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await page.emulateMedia({ colorScheme: "light" });
    let loggedIn = false;
    const user = employee();
    await page.route("**/api/me", route => loggedIn
      ? route.fulfill({ json: user })
      : route.fulfill({ status: 401 }));
    await page.route("**/api/logout", route => {
      expect(route.request().method()).toBe("POST");
      loggedIn = false;
      return route.fulfill({ status: 204 });
    });
    await page.goto("/?error=workspace");
    await expect(page.getByText(/Choose your Great Lakes/)).toBeVisible();
    await expect(page.getByRole("img", { name: "Great Lakes Auto Group" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "Employee sign-in" })).toBeVisible();
    await expect(page.getByText("Use your @egreatlakes.com email.", { exact: true })).toBeVisible();
    const dealership = page.getByRole("complementary", { name: "Our dealerships" });
    await expect(dealership).toBeVisible({ visible: showDealership });
    await expect(page.getByRole("link", { name: "Sign in with Google" })).toHaveAttribute("href", "/api/auth/google");
    await fits(page);
    await page.locator("label").filter({ hasText: "Dark mode" }).click();
    await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");

    loggedIn = true;
    await page.reload();
    await expect(page.getByRole("heading", { name: user.name })).toBeVisible();
    await expect(dealership).toHaveCount(0);
    await expect(page.getByText(user.email)).toBeVisible();
    await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
    await expect(page.getByRole("link", { name: "Manage Google Account" })).toHaveAttribute("href", "https://myaccount.google.com/");
    expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toContain(user.email);
    await fits(page);
    await page.locator("label").filter({ hasText: "Light mode" }).click();
    await expect(page.locator("html")).toHaveCSS("color-scheme", "light");
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page.getByText(/signed out/)).toBeVisible();
    await expect(page.getByText(user.email)).toHaveCount(0);
  });
}

test("the device theme tracks changes when storage is blocked", async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(window, "localStorage", {
      get() { throw new DOMException("Blocked", "SecurityError"); },
    });
  });
  await page.route("**/api/me", route => route.fulfill({ status: 401 }));
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  const color = page.locator('meta[name="theme-color"]');
  await expect(page.locator("html")).toHaveCSS("color-scheme", "light");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(color).toHaveAttribute("content", "#101522");
  await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
  await page.locator("label").filter({ hasText: "Light mode" }).click();
  await expect(color).toHaveAttribute("content", "#ffffff");
  await expect(page.locator("html")).toHaveCSS("color-scheme", "light");
});

test("the brand row and all dealership photos load locally", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.route("**/api/me", route => route.fulfill({ status: 401 }));
  await page.goto("/");
  const makes = page.locator("footer img");
  await expect(makes).toHaveCount(8);
  expect(await makes.evaluateAll(images => images.map(img => img.getAttribute("alt")))).toEqual([
    "Honda", "Hyundai", "Toyota", "Subaru", "Volkswagen", "Mercedes-Benz", "Mazda", "Volvo",
  ]);
  await expect.poll(() => makes.evaluateAll(images => images.every(img =>
    img instanceof HTMLImageElement && img.naturalWidth && img.src.startsWith(location.origin + "/")
  ))).toBe(true);

  const slide = page.locator("aside img.current");
  const photos = new Set();
  await expect(page.getByRole("button", { name: "Play slideshow" })).toBeVisible();
  for (let i = 0; i < 12; i++) {
    await expect(slide).toHaveCSS("opacity", "1");
    await expect(slide).toHaveCSS("animation-name", "none");
    photos.add(await slide.getAttribute("src"));
    await page.getByRole("button", { name: "Next dealership" }).click();
  }
  expect(photos.size).toBe(12);
  await expect(slide).toHaveAttribute("src", "/findlay.jpg");
  await page.getByRole("button", { name: "Previous dealership" }).click();
  await expect(page.getByText("Honda of Short Pump")).toBeVisible();
});

test("the slideshow crossfades and can be paused", async ({ page }) => {
  await page.clock.install();
  await page.route("**/api/me", route => route.fulfill({ status: 401 }));
  await page.goto("/");
  const slide = page.locator("aside img.current");
  const pause = page.getByRole("button", { name: "Pause slideshow" });
  await pause.click();
  await expect(page.locator("aside img")).toHaveCount(1);
  await page.clock.fastForward(7000);
  await expect(slide).toHaveAttribute("src", "/findlay.jpg");
  await page.getByRole("button", { name: "Play slideshow" }).click();
  await page.clock.fastForward(7000);
  await expect(slide).toHaveAttribute("src", "/dealerships/akron.webp");
  await expect(slide).toHaveCSS("animation-name", "dissolve");
  await expect(page.locator("aside img")).toHaveCount(2);
});

test("only a profile with directory access sees Users and opening it loads the directory", async ({ page }) => {
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/me", route => route.fulfill({ json: employee() }), { times: 1 });
  await page.route("**/api/access", route => {
    expect(route.request().method()).toBe("GET");
    return route.fulfill({ json: directory });
  });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: profile.name })).toBeVisible();
  await expect(nav(page, "Users")).toHaveCount(0);
  await page.reload();
  await expect(nav(page, "Users")).toBeVisible();
  expect((await page.requests()).filter(r => r.url().endsWith("/api/access"))).toHaveLength(0);
  await nav(page, "Users").click();
  await expect(page.getByText(colleague.email)).toBeVisible();
  await nav(page, "Profile").click();
  await expect(page.getByText(colleague.email)).toHaveCount(0);
});

for (const path of ["users", "locations", `users/${colleague.id}/permissions`]) {
  test(`a direct link to ${path} waits for global directory access before mounting`, async ({ page }) => {
    const pending = Promise.withResolvers<void>();
    const user = { ...profile, actions: { corporate: profile.actions.global, global: ["hub.grants.replace"] } };
    await page.route("**/api/me", async route => {
      await pending.promise;
      await route.fulfill({ json: user });
    });
    await page.route("**/api/access", route => route.fulfill({ json: siteDirectory }));
    await page.goto(`/#/${path}`);
    await expect(page.getByText("Checking your session…")).toBeVisible();
    await expect(page.getByRole("navigation")).toHaveCount(0);
    await expect(page.getByRole("heading")).toHaveCount(0);
    pending.resolve();
    await expect(page.getByRole("heading", { name: user.name })).toBeVisible();
    await expect(page).toHaveURL("/#/profile");
    await expect(page.getByRole("navigation")).toHaveCount(0);
    await expect(page.getByRole("alert")).toHaveCount(0);
    expect((await page.requests()).filter(r => r.url().endsWith("/api/access"))).toHaveLength(0);
  });
}

test("a direct permissions link keeps the header still and drops a draft if edit access is revoked", async ({ page }) => {
  const pending = Promise.withResolvers<void>();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/access", async route => {
    await pending.promise;
    await route.fulfill({ json: siteDirectory });
  });
  await page.goto(`/#/users/${root.id}/permissions`);
  await expect(page.getByText("Loading directory…")).toBeAttached();
  await expect(page.getByRole("heading")).toHaveCount(0);
  await expect(save(page)).toHaveCount(0);
  await page.evaluate(() => document.fonts.ready);
  const header = await nav(page, "Users").boundingBox();
  pending.resolve();
  await expect(grant(page).getByLabel("Role")).toHaveValue("root");
  await expect(nav(page, "Users")).toHaveAttribute("aria-current", "page");
  expect(await nav(page, "Users").boundingBox()).toEqual(header);
  await grant(page).getByRole("button", { name: "Remove grant" }).click();
  const viewer = { ...profile, actions: { global: ["hub.access.view"] } };
  await page.route("**/api/me", route => route.fulfill({ json: viewer }));
  await switchTabs(page);
  await expect(grant(page).getByText("Root", { exact: true })).toBeVisible();
  await expect(grant(page).getByText("Global", { exact: true })).toBeVisible();
  await grant(page).getByText("4 permissions").click();
  await expect(grant(page).getByText("View the directory")).toBeVisible();
  await expect(save(page)).toHaveCount(0);
  expect(await nav(page, "Users").boundingBox()).toEqual(header);
});

test("a directory returned for another account never opens the requested user", async ({ page }) => {
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/access", route => route.fulfill({ json: { ...directory, actorId: colleague.id } }));
  await page.goto(`/#/users/${colleague.id}/permissions`);
  await expect(page.getByRole("heading", { name: profile.name })).toBeVisible();
  await expect(nav(page, "Profile")).toHaveAttribute("aria-current", "page");
  await expectEditorCleared(page);
  expect((await page.requests()).filter(r => r.url().endsWith("/api/access"))).toHaveLength(1);
});

test("role and text filters combine across pages and survive a round trip to permissions", async ({ page }) => {
  const people = Array.from({ length: 15 }, (_, i) => ({
    ...colleague, id: `00000000-0000-4000-8000-${String(i).padStart(12, "0")}`, name: `Staff ${i}`, grants: [corporateIT],
  }));
  await openDirectory(page, directory, [root, colleague, ...people]);
  const role = page.getByRole("combobox", { name: "Filter by role" });
  const search = page.getByRole("textbox", { name: "Filter by name or email" });
  await expect(role.locator('optgroup[label="IT"] option')).toHaveCount(2);
  await role.selectOption({ label: "IT" });
  await expect(permissions(page, root)).toHaveCount(0);
  await page.getByRole("button", { name: "Next page" }).click();
  await permissions(page, people[14]).click();
  await expect(grant(page).getByLabel("Role")).toHaveValue("it");
  await page.goBack();
  await expect(permissions(page, people[14])).toBeVisible();
  await expect(permissions(page, people[0])).toHaveCount(0);
  await search.fill("staff 0");
  await expect(permissions(page, people[0])).toBeVisible();
  await role.selectOption({ label: "No roles" });
  await expect(page.getByText("No matching users")).toBeVisible();
  await search.clear();
  await expect(permissions(page, colleague)).toBeVisible();
  await expect(page.getByRole("table", { name: "Users" }).getByRole("link", { name: /^Permissions for/ })).toHaveCount(1);
});

for (const width of [320, 390, 768, 1024, 1440]) {
  test(`users, permissions and locations fit at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await openDirectory(page, siteDirectory);
    const table = page.getByRole("table", { name: "Users" });
    await expect(table).toBeVisible();
    await expect(table.getByText(root.email)).toBeVisible();
    const signOut = await page.getByRole("button", { name: "Sign out" }).boundingBox();
    const logo = await page.locator(".wordmark").boundingBox();
    expect(Math.abs(signOut!.y + signOut!.height / 2 - logo!.y - logo!.height / 2)).toBeLessThan(2);
    await fits(page);
    await permissions(page, root).click();
    await expect(page.getByRole("heading", { name: root.name })).toBeVisible();
    await expect(grant(page).getByLabel("Scope")).toHaveValue("global");
    await fits(page);
    await nav(page, "Locations").click();
    await expect(page.getByText(dealership.name)).toBeVisible();
    await fits(page);
  });
}

for (const kind of ["rooftop", "dealership"]) {
  test(`a user allowed to add a ${kind} sees only that registration action`, async ({ page }) => {
    const actions = { global: ["hub.access.view", `hub.${kind}s.create`] };
    await page.route("**/api/me", route => route.fulfill({ json: { ...profile, actions } }));
    await page.route("**/api/access", route => route.fulfill({ json: siteDirectory }));
    await page.goto("/#/locations");
    await expect(page.getByRole("button", { name: /^Add / })).toHaveText(`Add ${kind}`);
  });
}

test("empty locations require a rooftop, then both registrations send the actor UUID", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await page.emulateMedia({ colorScheme: "dark" });
  for (const [path, { id, ...body }] of [["rooftops", rooftop], ["dealerships", dealership]] as const) {
    await page.route(`**/api/${path}`, route => {
      const request = route.request();
      expect(request.method()).toBe("POST");
      expect(request.headers()["content-type"]).toBe("application/json");
      expect(request.postDataJSON()).toEqual({ expectedActorId: root.id, ...body });
      return route.fulfill({ json: { id, ...body } });
    });
  }
  await openDirectory(page);
  await permissions(page, colleague).click();
  await page.getByRole("button", { name: "Add grant" }).click();
  await grant(page).getByLabel("Role").selectOption("it");
  const scopes = grant(page).getByLabel("Scope").getByRole("option");
  await expect(scopes).toHaveText(["Corporate · All dealerships"]);
  await nav(page, "Locations").click();
  const addStore = page.getByRole("button", { name: "Add dealership" });
  await expect(addStore).toBeDisabled();
  await page.getByRole("button", { name: "Add rooftop" }).click();
  await fits(page);
  await page.getByLabel("Rooftop name").fill(rooftop.name);
  await page.getByRole("button", { name: "Register rooftop" }).click();
  await addStore.click();
  const parent = page.getByRole("combobox", { name: "Parent rooftop" });
  await parent.selectOption({ label: rooftop.name });
  await page.getByLabel("Dealership name").fill(dealership.name);
  await page.getByRole("button", { name: "Register dealership" }).click();
  await expect(page.getByRole("heading", { name: "Findlay" })).toBeVisible();
  await expect(page.getByRole("listitem")).toHaveText("Toyota");
  await nav(page, "Users").click();
  await permissions(page, colleague).click();
  await page.getByRole("button", { name: "Add grant" }).click();
  const role = grant(page).getByLabel("Role");
  await expect(role.locator('optgroup[label="IT"] option')).toHaveCount(2);
  await role.selectOption("it_director");
  await expect(scopes).toHaveText(["Corporate · All dealerships"]);
  await role.selectOption("general_manager");
  await expect(scopes).toHaveText(["Select a scope", "Rooftop · Findlay", "Dealership · Findlay / Toyota"]);
  await fits(page);
});

test("a registration retry preserves the name and reuses a matching rooftop", async ({ page }) => {
  const rooftop = { id: "985906e0-038c-4577-b31b-08994a8ca74e", name: "Akron" };
  await page.route("**/api/rooftops", route => route.fulfill({ json: rooftop }));
  await page.route("**/api/rooftops", route => route.fulfill({ status: 503 }), { times: 1 });
  await openDirectory(page, { ...directory, rooftops: [rooftop] });
  await nav(page, "Locations").click();
  await page.getByRole("button", { name: "Add rooftop" }).click();
  const name = page.getByLabel("Rooftop name");
  const register = page.getByRole("button", { name: "Register rooftop" });
  await name.fill("akron");
  await register.click();
  await expect(page.getByText(/Couldn’t register/)).toBeVisible();
  await expect(name).toHaveValue("akron");
  await register.click();
  await expect(page.getByText("Registered Akron")).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.getByRole("button", { name: "Add rooftop" }).click();
  await expect(name).toHaveValue("");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Add dealership" }).click();
  await expect(page.getByRole("option", { name: rooftop.name })).toHaveCount(1);
});

test("filtering by name and email keeps the selected user UUID across duplicate emails", async ({ page }) => {
  await openDirectory(page, directory, [root, { ...colleague, email: root.email }]);
  const filter = page.getByRole("textbox", { name: "Filter by name or email" });
  const actor = permissions(page, root);
  const other = permissions(page, colleague);
  await filter.fill("  stONE ");
  await expect(actor).toHaveCount(0);
  await other.click();
  await expect(page.getByText("No grants")).toBeVisible();
  await expect(page).toHaveURL(`/#/users/${colleague.id}/permissions`);
  await page.goBack();
  await expect(filter).toHaveValue("  stONE ");
  await filter.fill("ALEX.LAKE.");
  await expect(actor).toBeVisible();
  await expect(other).toBeVisible();
  await actor.click();
  await expect(grant(page).getByLabel("Role")).toHaveValue("root");
  await expect(grant(page).getByLabel("Scope")).toHaveValue("global");
  await expect(page).toHaveURL(`/#/users/${root.id}/permissions`);
  await page.getByRole("main").getByRole("link", { name: "Users" }).click();
  await filter.fill("nobody");
  await expect(page.getByText("No matching users")).toBeVisible();
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(actor).toBeVisible();
});

test("narrow editor saves corporate, rooftop and dealership roles and uses the returned revision", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await openDirectory(page, siteDirectory);
  await draftGrant(page);
  const add = page.getByRole("button", { name: "Add grant" });
  await add.click();
  await expect(save(page)).toBeDisabled();
  const site = grant(page, 2);
  await site.getByLabel("Role").selectOption("it");
  await expect(site.getByLabel("Scope")).toBeDisabled();
  await expect(page.getByText("Use each role only once per scope.")).toBeVisible();
  await expect(save(page)).toBeDisabled();
  await site.getByLabel("Role").selectOption("general_manager");
  await expect(site.getByLabel("Scope")).toHaveValue("");
  await expect(save(page)).toBeDisabled();
  await site.getByLabel("Scope").selectOption({ label: "Rooftop · Findlay" });
  await site.getByLabel("Role").selectOption({ label: "Sales Manager" });
  await add.click();
  const store = grant(page, 3);
  await store.getByLabel("Role").selectOption("sales_associate");
  await store.getByLabel("Scope").selectOption({ label: "Dealership · Findlay / Toyota" });
  await fits(page);

  const manager: Grant = { role: "sales_manager", scope: { kind: "rooftop", id: rooftop.id } };
  const associate: Grant = { role: "sales_associate", scope: { kind: "dealership", id: dealership.id } };
  const saved = { ...colleague, name: "Jordan Bell", revision: 3, grants: [corporateIT, associate, manager] };
  await mockUsers(page, [root, saved]);
  await page.route("**/api/access", route => {
    expectWrite(route, colleague, [corporateIT, manager, associate]);
    return route.fulfill({ json: saved });
  }, { times: 1 });
  await save(page).click();
  await expect(page.getByText("Grants saved.")).toBeVisible();
  await nav(page, "Users").click();
  await permissions(page, root).click();
  await nav(page, "Users").click();
  await permissions(page, saved).click();
  await expect(grant(page, 2).getByLabel("Scope")).toHaveValue(`dealership/${dealership.id}`);
  await expect(grant(page, 3).getByLabel("Role")).toHaveValue("sales_manager");
  await grant(page, 2).getByRole("button", { name: "Remove grant" }).click();
  await page.route("**/api/access", route => {
    expectWrite(route, saved, [corporateIT, manager]);
    return route.fulfill({ json: { ...saved, revision: 4, grants: [corporateIT, manager] } });
  });
  await save(page).click();
  await expect(page.getByText("Grants saved.")).toBeVisible();
  await fits(page);
});

test("promotion and self-demotion with a shared email refresh only the actor’s profile", async ({ page }) => {
  const other = { ...colleague, email: root.email };
  await openDirectory(page, siteDirectory, [root, other]);
  await draftGrant(page);
  const scope = grant(page).getByLabel("Scope");
  await grant(page).getByLabel("Role").selectOption("sales_manager");
  await scope.selectOption({ label: "Rooftop · Findlay" });
  await grant(page).getByLabel("Role").selectOption("root");
  await expect(scope).toBeDisabled();
  await expect(scope).toHaveValue("global");
  await page.route("**/api/access", route => {
    expectWrite(route, other, root.grants);
    return route.fulfill({ json: { ...other, revision: 1, grants: root.grants } });
  }, { times: 1 });
  await save(page).click();
  await expect(page.getByText("Grants saved.")).toBeVisible();
  expect((await page.requests()).filter(r => r.url().endsWith("/api/me"))).toHaveLength(1);
  await nav(page, "Users").click();
  await permissions(page, root).click();
  await grant(page).getByRole("button", { name: "Remove grant" }).click();
  await page.route("**/api/access", route => {
    expectWrite(route, root, []);
    return route.fulfill({ json: { ...root, revision: 2, grants: [] } });
  });
  await page.route("**/api/me", route => route.fulfill({ json: employee() }));
  const refreshed = page.waitForResponse("**/api/me");
  await save(page).click();
  await refreshed;
  await expect(page.getByRole("heading", { name: root.name })).toBeVisible();
  await expect(nav(page, "Users")).toHaveCount(0);
  await expectEditorCleared(page);
});

for (const [error, target, message] of [
  ["stale_grants", colleague, /Someone else changed/],
  ["stale_accounts", colleague, /Linked accounts changed/],
  ["last_root", root, /needs at least one Root/],
] as const) {
  test(`409 ${error} explains the conflict and reloads grants and revision before another save`, async ({ page }) => {
    await openDirectory(page, siteDirectory);
    await permissions(page, target).click();
    if (target === root) await page.getByRole("button", { name: "Remove grant" }).click();
    else {
      await page.getByRole("button", { name: "Add grant" }).click();
      await grant(page).getByLabel("Role").selectOption("it");
    }
    const after: Grant[] = target === root ? [] : [corporateIT];
    const latest = { ...target, revision: 7, accountRevision: 4, grants: [corporateIT, ...target.grants] };
    await mockUsers(page, [latest]);
    await page.route("**/api/access", route => {
      expect(route.request().method()).toBe("GET");
      return route.fulfill({ json: siteDirectory });
    }, { times: 1 });
    await page.route("**/api/access", route => {
      expectWrite(route, target, after);
      return route.fulfill({ status: 409, json: { error } });
    }, { times: 1 });
    await save(page).click();
    await expect(page.getByText(message)).toBeVisible();
    await expect(grant(page).getByLabel("Role")).toHaveValue("it");
    await grant(page).getByLabel("Role").selectOption("it_director");
    const changed: Grant[] = [{ ...corporateIT, role: "it_director" }, ...target.grants];
    await page.route("**/api/access", route => {
      expectWrite(route, latest, changed);
      return route.fulfill({ json: { ...latest, revision: 8, grants: changed } });
    });
    const saved = page.waitForResponse("**/api/access");
    await save(page).click();
    expect((await saved).status()).toBe(200);
  });
}

for (const delayed of ["save", "conflict reload"]) {
  test(`a delayed ${delayed} cannot replace a newer grant revision after navigation`, async ({ page }) => {
    await ignoreAccessAbort(page);
    await openDirectory(page, siteDirectory);
    await draftGrant(page);
    const first = { ...colleague, revision: 1, grants: [corporateIT] };
    const conflict = { status: 409, json: { error: "stale_grants" } };
    const pending = Promise.withResolvers<void>();
    const started = Promise.withResolvers<void>();
    await page.route("**/api/access", async route => {
      started.resolve();
      await pending.promise;
      await route.fulfill({ json: delayed === "save" ? first : siteDirectory });
    }, { times: 1 });
    if (delayed === "conflict reload") {
      await page.route("**/api/access", route => route.fulfill(conflict), { times: 1 });
    }
    await save(page).click();
    await started.promise;
    await nav(page, "Users").click();
    await draftGrant(page);
    const role = grant(page).getByLabel("Role");
    await role.selectOption("it_director");
    await mockUsers(page, [root, first]);
    await page.route("**/api/access", route => route.fulfill({ json: siteDirectory }), { times: 1 });
    await page.route("**/api/access", route => route.fulfill(conflict), { times: 1 });
    await save(page).click();
    await expect(page.getByText(/Someone else changed/)).toBeVisible();
    await role.selectOption("it_director");
    const grants = [{ ...corporateIT, role: "it_director" }];
    await mockUsers(page, [root, { ...first, revision: 2, grants }]);
    await page.route("**/api/access", route => {
      expectWrite(route, first, grants);
      return route.fulfill({ json: { ...first, revision: 2, grants } });
    }, { times: 1 });
    await save(page).click();
    await expect(page.getByText("Grants saved.")).toBeVisible();
    const late = page.waitForResponse("**/api/access");
    pending.resolve();
    await (await late).finished();
    await nav(page, "Users").click();
    await permissions(page, colleague).click();
    await expect(role).toHaveValue("it_director");
  });
}

test("retrying a failed conflict reload replaces the draft with the saved grants", async ({ page }) => {
  await openDirectory(page, siteDirectory);
  await draftGrant(page);
  const latest = { ...colleague, revision: 1, grants: [{ ...corporateIT, role: "it_director" }] };
  await mockUsers(page, [root, latest]);
  await page.route("**/api/access", route => route.fulfill({ status: 503 }), { times: 1 });
  await page.route("**/api/access", route => route.fulfill({
    status: 409, json: { error: "stale_grants" },
  }), { times: 1 });
  await save(page).click();
  await page.getByRole("button", { name: "Reload grants" }).click();
  await expect(grant(page).getByLabel("Role")).toHaveValue("it_director");
  await expect(save(page)).toBeDisabled();
});

test("a changed actor during conflict reload clears the editor and rechecks the profile", async ({ page }) => {
  await openDirectory(page, siteDirectory);
  await draftGrant(page);
  await page.route("**/api/me", route => route.fulfill({ json: { ...profile, name: "New Root" } }));
  await page.route("**/api/access", route => route.fulfill({ json: { ...siteDirectory, actorId: colleague.id } }));
  await page.route("**/api/access", route => route.fulfill({
    status: 409, json: { error: "stale_grants" },
  }), { times: 1 });
  await save(page).click();
  await expect(page.getByRole("heading", { name: "New Root" })).toBeVisible();
  await expect(nav(page, "Profile")).toHaveAttribute("aria-current", "page");
  await expectEditorCleared(page);
});

for (const failure of ["503", "transport"]) {
  test(`${failure} failure preserves the active draft and original revision for retry`, async ({ page }) => {
    const current = { ...colleague, revision: 6 };
    await openDirectory(page, siteDirectory, [root, current]);
    await draftGrant(page);
    await page.route("**/api/access", route => {
      expectWrite(route, current, [corporateIT]);
      return route.fulfill({ json: { ...current, revision: 7, grants: [corporateIT] } });
    });
    await page.route("**/api/access", route => {
      expectWrite(route, current, [corporateIT]);
      return failure === "503" ? route.fulfill({ status: 503 }) : route.abort();
    }, { times: 1 });
    await save(page).click();
    await expect(page.getByText(/Couldn’t save grants/)).toBeVisible();
    await expect(grant(page).getByLabel("Role")).toHaveValue("it");
    await save(page).click();
    await expect(page.getByText("Grants saved.")).toBeVisible();
  });
}

for (const order of ["before", "after"]) {
  test(`offline reset ${order} save failure discards the draft across reconnect`, async ({ page, context }) => {
    await ignoreAccessAbort(page);
    await openDirectory(page, siteDirectory);
    await draftGrant(page);
    const pending = Promise.withResolvers<void>();
    await page.route("**/api/access", async route => {
      expectWrite(route, colleague, [corporateIT]);
      await pending.promise;
      await route.fulfill({ status: 503 });
    }, { times: 1 });
    const started = page.waitForRequest("**/api/access");
    const failed = page.waitForResponse("**/api/access");
    await save(page).click();
    await started;
    if (order === "before") {
      await context.setOffline(true);
      await expect(page.getByText("You’re offline")).toBeVisible();
    }
    pending.resolve();
    await (await failed).finished();
    if (order === "after") {
      await expect(page.getByText(/Couldn’t save grants/)).toBeVisible();
      await context.setOffline(true);
    }
    await expect(page.getByText("You’re offline")).toBeVisible();
    await expectEditorCleared(page);
    await context.setOffline(false);
    await expect(nav(page, "Profile")).toHaveAttribute("aria-current", "page");
    await expectEditorCleared(page);
    await nav(page, "Users").click();
    await permissions(page, colleague).click();
    await expect(page.getByText("No grants")).toBeVisible();
  });
}

for (const status of [401, 403]) {
  test(`a pending grant write receiving ${status} clears private data on loss of authority`, async ({ page }) => {
    await openDirectory(page, siteDirectory);
    await draftGrant(page);
    const pending = Promise.withResolvers<void>();
    await page.route("**/api/me", route => route.fulfill({ json: employee() }));
    await page.route("**/api/access", async route => {
      expectWrite(route, colleague, [corporateIT]);
      await pending.promise;
      await route.fulfill({ status });
    });
    const started = page.waitForRequest("**/api/access");
    await save(page).click();
    await started;
    await expect(grant(page).getByLabel("Role")).toBeDisabled();
    await expect(page.getByRole("button", { name: "Add grant" })).toBeDisabled();
    await expect(save(page)).toBeDisabled();
    pending.resolve();
    await expect(nav(page, "Users")).toHaveCount(0);
    const name = status === 401 ? "Employee sign-in" : profile.name;
    await expect(page.getByRole("heading", { name })).toBeVisible();
    await expectEditorCleared(page);
  });
}

for (const reset of ["logout", "expiry"]) {
  test(`${reset} clears the draft and ignores a late successful save`, async ({ page }) => {
    await page.clock.install();
    await ignoreAccessAbort(page);
    await openDirectory(page, siteDirectory);
    await draftGrant(page);
    const pending = Promise.withResolvers<void>();
    await page.route("**/api/access", async route => {
      expectWrite(route, colleague, [corporateIT]);
      await pending.promise;
      await route.fulfill({ json: { ...colleague, revision: 1, grants: [corporateIT] } });
    });
    const started = page.waitForRequest("**/api/access");
    await save(page).click();
    await started;
    if (reset === "logout") {
      await page.route("**/api/logout", route => route.fulfill({ status: 204 }));
      await page.getByRole("button", { name: "Sign out" }).click();
    } else {
      await page.clock.fastForward(Date.parse(profile.expiresAt) - Date.now() + 1000);
    }
    await expect(page.getByRole("heading", { name: "Employee sign-in" })).toBeVisible();
    await expectEditorCleared(page);
    const late = page.waitForResponse("**/api/access");
    pending.resolve();
    await (await late).finished();
    await expect(page.getByText(profile.email)).toHaveCount(0);
    await expectEditorCleared(page);
  });
}

test("a directory 401 clears the account and shows sign-in", async ({ page }) => {
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/access", route => route.fulfill({ status: 401 }));
  await page.goto("/");
  await nav(page, "Users").click();
  await expect(page.getByRole("heading", { name: "Employee sign-in" })).toBeVisible();
  await expect(page.getByText(profile.email)).toHaveCount(0);
});

test("a directory 403 refreshes the profile after losing Root", async ({ page }) => {
  await page.route("**/api/me", route => route.fulfill({ json: employee() }));
  await page.route("**/api/me", route => route.fulfill({ json: profile }), { times: 1 });
  await page.route("**/api/access", route => route.fulfill({ status: 403 }));
  await page.goto("/");
  const recheck = page.waitForResponse("**/api/me");
  await nav(page, "Users").click();
  await recheck;
  await expect(page.getByText(profile.email)).toBeVisible();
  await expect(nav(page, "Users")).toHaveCount(0);
});

test("a changed actor gets 403 on registration, clears the directory and refreshes the profile", async ({ page }) => {
  await openDirectory(page);
  const next = { ...profile, name: "Morgan Lee", email: "morgan@example.test" };
  await page.route("**/api/me", route => route.fulfill({ json: next }));
  await page.route("**/api/rooftops", route => {
    expect(route.request().postDataJSON()).toEqual({ expectedActorId: root.id, name: "Findlay" });
    return route.fulfill({ status: 403 });
  });
  await nav(page, "Locations").click();
  await page.getByRole("button", { name: "Add rooftop" }).click();
  await page.getByLabel("Rooftop name").fill("Findlay");
  await page.getByRole("button", { name: "Register rooftop" }).click();
  await expect(page.getByRole("heading", { name: next.name })).toBeVisible();
  await expect(nav(page, "Profile")).toHaveAttribute("aria-current", "page");
  await expect(page.getByText(colleague.email)).toHaveCount(0);
});

test("a session reset discards late directory data even if the transport ignores abort", async ({ page }) => {
  await ignoreAccessAbort(page);
  const pending = Promise.withResolvers<void>();
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await mockUsers(page, [root]);
  await page.route("**/api/access", route => route.fulfill({ json: directory }));
  await page.route("**/api/access", async route => {
    await pending.promise;
    await route.fulfill({ json: directory });
  }, { times: 1 });
  await page.goto("/");
  const loading = page.waitForRequest("**/api/access");
  await nav(page, "Users").click();
  await loading;
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await nav(page, "Users").click();
  await expect(permissions(page, root)).toBeVisible();
  const late = page.waitForResponse("**/api/access");
  pending.resolve();
  await (await late).finished();
  await expect(page.getByText(colleague.email)).toHaveCount(0);
});

async function switchTabs(page: Page) {
  const request = page.waitForRequest("**/api/me");
  await page.evaluate(() => {
    Object.defineProperty(document, "hidden", { configurable: true, value: true });
    document.dispatchEvent(new Event("visibilitychange"));
    Reflect.deleteProperty(document, "hidden");
    document.dispatchEvent(new Event("visibilitychange"));
  });
  await request;
}

test("tab return keeps the page and draft mounted through a slow session check", async ({ page }) => {
  await openDirectory(page, siteDirectory);
  await draftGrant(page);
  const pending = Promise.withResolvers<void>();
  await page.route("**/api/me", async route => {
    await pending.promise;
    await route.fulfill({ json: profile });
  });
  const refreshed = page.waitForResponse("**/api/me");
  await switchTabs(page);
  await expect(page.getByText("Checking your session…")).toHaveCount(0);
  await expect(page.getByRole("complementary", { name: "Our dealerships" })).toHaveCount(0);
  await expect(grant(page).getByLabel("Role")).toHaveValue("it");
  pending.resolve();
  await (await refreshed).finished();
  await expect(grant(page).getByLabel("Role")).toHaveValue("it");
  expect((await page.requests()).filter(r => r.url().endsWith("/api/access"))).toHaveLength(1);
});

for (const event of ["expired", "account changed", "access revoked"]) {
  test(`tab return discards private grants when ${event}`, async ({ page }) => {
    await openDirectory(page, siteDirectory);
    await draftGrant(page);
    const next = event === "account changed" ? { ...profile, id: colleague.id } : employee();
    await page.route("**/api/me", route => route.fulfill(event === "expired" ? { status: 401 } : { json: next }));
    await switchTabs(page);
    await expectEditorCleared(page);
    if (event === "account changed") await expect(nav(page, "Profile")).toHaveAttribute("aria-current", "page");
    else await expect(nav(page, "Users")).toHaveCount(0);
  });
}

test("directory access alone renders a read-only module", async ({ page }) => {
  const user = { ...profile, actions: { global: ["hub.access.view"], corporate: ["hub.grants.replace"] } };
  await page.route("**/api/me", route => route.fulfill({ json: user }));
  await page.route("**/api/access", route => route.fulfill({ json: siteDirectory }));
  await page.goto("/");
  await nav(page, "Users").click();
  await permissions(page, root).click();
  await expect(grant(page).getByText("Root", { exact: true })).toBeVisible();
  await expect(grant(page).getByText("Global", { exact: true })).toBeVisible();
  await grant(page).getByText("4 permissions").click();
  await expect(grant(page).getByText("View the directory")).toBeVisible();
  await expect(page.getByRole("combobox")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Add grant|Save grants|Remove grant/ })).toHaveCount(0);
  await nav(page, "Locations").click();
  await expect(page.getByText(dealership.name)).toBeVisible();
  await expect(page.getByRole("button", { name: /Add rooftop|Add dealership/ })).toHaveCount(0);
});

test("a database-defined helper role offers dealership assignments only", async ({ page }) => {
  await openDirectory(page, siteDirectory);
  await draftGrant(page);
  await grant(page).getByLabel("Role").selectOption("runner");
  await expect(grant(page).getByLabel("Scope").getByRole("option")).toHaveText(["Dealership · Findlay / Toyota"]);
});

test("a restored page checks the session before showing a profile", async ({ page }) => {
  const user = employee();
  await page.route("**/api/me", r => r.fulfill({ status: 401 }));
  await page.route("**/api/me", r => r.fulfill({ json: user }), { times: 1 });
  await page.goto("/");
  await expect(page.getByText(user.email)).toBeVisible();
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true })));
  await expect(page.getByText(user.email)).toHaveCount(0);
  await expect(page.getByText("Checking your session…")).toBeVisible();
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })));
  await expect(page.getByRole("heading", { name: "Employee sign-in" })).toBeVisible();
  await expect(page.getByText(user.email)).toHaveCount(0);
});

test("retrying a profile request restores the account", async ({ page }) => {
  const user = employee();
  await page.route("**/api/me", r => r.fulfill({ json: user }));
  await page.route("**/api/me", r => r.fulfill({ status: 503 }), { times: 1 });
  await page.goto("/");
  await expect(page.getByText("Can’t connect to the server")).toBeVisible();
  await page.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByText(user.email)).toBeVisible();
});

test("a failed logout keeps the profile hidden until retry", async ({ page }) => {
  const user = employee();
  const pending = Promise.withResolvers<void>();
  await page.route("**/api/me", r => r.fulfill({ json: user }));
  await page.route("**/api/logout", r => r.fulfill({ status: 204 }));
  await page.route("**/api/logout", async route => {
    await pending.promise;
    await route.fulfill({ status: 503 });
  }, { times: 1 });
  await page.goto("/");
  await page.getByRole("button", { name: "Sign out" }).evaluate(button => {
    (button as HTMLButtonElement).click();
    window.dispatchEvent(new Event("online"));
  });
  const reconnect = () => page.evaluate(() => {
    window.dispatchEvent(new Event("pagehide"));
    window.dispatchEvent(new Event("online"));
  });
  await expect(page.getByText("Signing out…")).toBeVisible();
  await reconnect();
  pending.resolve();
  await expect(page.getByText("Sign-out incomplete")).toBeVisible();
  await reconnect();
  await expect(page.getByText(user.email)).toHaveCount(0);
  await page.getByRole("button", { name: "Retry sign out" }).click();
  await expect(page.getByText(/signed out/)).toBeVisible();
  expect((await page.requests()).filter(r => r.url().endsWith("/api/me"))).toHaveLength(1);
});

test("session expiry clears the visible identity", async ({ page }) => {
  await page.route("**/api/me", r => r.fulfill({ json: {
    ...employee(), expiresAt: new Date(Date.now() + 1500).toISOString(),
  }}));
  await page.goto("/");
  await expect(page.getByText(employee().email)).toBeVisible();
  await expect(page.getByText(/Your session ended/)).toBeVisible();
  await expect(page.getByText(employee().email)).toHaveCount(0);
});

test.describe("installed app", () => {
  test.use({ serviceWorkers: "allow" });
  test("an offline reload shows the shell without a cached identity, directory or draft", async ({ page, context }) => {
    await openDirectory(page, siteDirectory);
    await expect(page.getByText(colleague.email)).toBeVisible();
    await page.evaluate(async () => { await navigator.serviceWorker.ready; });
    await page.reload();
    await draftGrant(page);
    await expect(grant(page).getByLabel("Role")).toHaveValue("it");
    const keys = await page.evaluate(async () => {
      const cachesByName = await Promise.all((await caches.keys()).map(name => caches.open(name)));
      const requests = await Promise.all(cachesByName.map(cache => cache.keys()));
      return requests.flat().map(request => new URL(request.url).pathname);
    });
    expect(keys).toContain("/index.html");
    expect(keys).toContain("/great-lakes.jpg");
    expect(keys).toContain("/findlay.jpg");
    expect(keys.some(key => key.startsWith("/api/"))).toBe(false);
    await context.setOffline(true);
    await page.reload();
    await expect(page.getByText("You’re offline")).toBeVisible();
    await expect(page.getByText(profile.email)).toHaveCount(0);
    await expectEditorCleared(page);
  });
});

test("a direct permissions URL loads a user outside the first page by UUID", async ({ page }) => {
  const people = Array.from({ length: 12 }, (_, i) => ({
    ...colleague, id: `00000000-0000-4000-9000-${String(i).padStart(12, "0")}`, name: `Member ${i}`,
  }));
  await mockUsers(page, people);
  await page.route("**/api/me", route => route.fulfill({ json: profile }));
  await page.route("**/api/access", route => route.fulfill({ json: directory }));
  await page.goto(`/#/users/${people[11].id}/permissions`);
  await expect(page.getByRole("heading", { name: people[11].name })).toBeVisible();
  expect((await page.requests()).filter(req => new URL(req.url()).pathname === "/api/users")).toHaveLength(0);
});

test("superseded search results cannot replace a newer filter", async ({ page }) => {
  await ignoreAccessAbort(page);
  await openDirectory(page);
  await expect(permissions(page, colleague)).toBeVisible();
  const pending = Promise.withResolvers<void>();
  const started = Promise.withResolvers<void>();
  await page.route(url => url.pathname === "/api/users" && url.searchParams.get("q") === "Jordan", async route => {
    started.resolve();
    await pending.promise;
    await route.fulfill({ json: userPage([colleague], 1) });
  });
  const search = page.getByRole("textbox", { name: "Filter by name or email" });
  await search.fill("Jordan");
  await started.promise;
  await search.fill("Alex");
  await expect(permissions(page, root)).toBeVisible();
  await expect(permissions(page, colleague)).toHaveCount(0);
  const late = page.waitForResponse(response => new URL(response.url()).searchParams.get("q") === "Jordan");
  pending.resolve();
  await (await late).finished();
  await expect(permissions(page, root)).toBeVisible();
  await expect(permissions(page, colleague)).toHaveCount(0);
});

test("an accountless user has no sign-in time or provider addresses", async ({ page }) => {
  await openDirectory(page, directory, [{ ...colleague, email: null, googleCount: 0 }]);
  await page.route(`**/api/users/${colleague.id}/accounts*`, route => route.fulfill({ json: userPage([], 1) }));
  await expect(page.getByText("No email")).toBeVisible();
  await page.getByRole("link", { name: `Accounts for ${colleague.name}` }).click();
  await expect(page.getByText("Never", { exact: true })).toBeVisible();
  await expect(page.getByText("No accounts", { exact: true })).toBeVisible();
});

for (const width of [320, 390, 768, 1024, 1440]) {
  test(`a viewer pages through mixed accounts and returns to the filtered list at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const mixed = { ...colleague, googleCount: 10, entraCount: 1, missingCount: 1, needsReview: true };
    const viewer = { ...profile, actions: { global: ["hub.access.view"] } };
    const google = Array.from({ length: 10 }, (_, n) => ({
      id: `00000000-1111-4000-8000-${String(n).padStart(12, "0")}`, userId: mixed.id,
      provider: "google", displayName: `Google Account ${n}`, email: profile.email, state: "active",
      location: null, lastSeenAt: profile.joinedAt, missingSince: n === 0 ? profile.signedInAt : null, verifiedForLogin: false,
    }));
    const guest = {
      id: "115be102-0dc3-4b5c-978e-82fe75dfdd19", userId: mixed.id, provider: "entra",
      displayName: "Guest account", email: null, upn: "guest#EXT#@tenant.example.test", userType: "Guest",
      state: "disabled", location: null, lastSeenAt: profile.joinedAt, missingSince: null, verifiedForLogin: false,
    };
    await mockUsers(page, [root, mixed]);
    await page.route("**/api/me", route => route.fulfill({ json: viewer }));
    await page.route("**/api/access", route => route.fulfill({ json: directory }));
    await page.route(`**/api/users/${mixed.id}/accounts*`, route => {
      const number = Number(new URL(route.request().url()).searchParams.get("page") ?? 1);
      return route.fulfill({ json: userPage([...google, guest], number) });
    });
    await page.goto("/#/users");
    const filters = page.getByRole("button", { name: "Filters", exact: true });
    if (width <= 740) await filters.click();
    const provider = page.getByRole("combobox", { name: "Filter by provider" });
    const review = page.getByRole("checkbox", { name: "Needs review" });
    await provider.selectOption("both");
    await review.check();
    await expect(permissions(page, root)).toHaveCount(0);
    await expect(page.getByText("1 missing")).toBeVisible();
    await fits(page);
    await page.getByRole("link", { name: `Accounts for ${mixed.name}` }).click();
    await expect(page.getByText("Google Account 0", { exact: true })).toBeVisible();
    await expect(page.getByText("Never", { exact: true })).toBeVisible();
    await fits(page);
    await page.getByRole("button", { name: "Next page" }).click();
    await expect(page.getByText(guest.upn, { exact: true })).toBeVisible();
    await expect(page.getByText(/Disabled/)).toBeVisible();
    await fits(page);
    await page.goBack();
    if (width <= 740) await filters.click();
    await expect(provider).toHaveValue("both");
    await expect(review).toBeChecked();
    await expect(permissions(page, mixed)).toBeVisible();
    const paths = (await page.requests()).map(request => new URL(request.url()).pathname);
    expect(paths.filter(path => /^\/api\/(accounts\/|directory-sync|account-decisions)/.test(path))).toEqual([]);
  });
}
