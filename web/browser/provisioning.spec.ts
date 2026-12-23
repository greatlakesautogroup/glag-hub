import { expect, test, type Page } from "@playwright/test";
import { colleague, directory, fits, mockUsers, nav, profile, root, userPage, type FixtureUser } from "./directory-fixtures.ts";

const rooftopId = "c1152e38-f65e-483f-95a4-1ca7b783f5a1";
const store = { id: "2a4f8905-29f6-4256-8d3e-100000000001", name: "Toyota", rooftopId };
const second = { ...store, id: "2a4f8905-29f6-4256-8d3e-100000000002", name: "Honda" };
const target = { dealershipId: store.id, googlePath: "/Stores/Findlay/Toyota", entraOffice: "Findlay Toyota", revision: 3 };
const alternate = { dealershipId: second.id, googlePath: "/Stores/Findlay/Honda", entraOffice: "", revision: 7 };
const catalog = {
  ...directory, rooftops: [{ id: rooftopId, name: "Findlay" }], dealerships: [store, second],
  domains: [{ provider: "google", name: profile.domain }, { provider: "entra", name: "tenant.example.test" }],
  placements: [target, alternate],
};
const actions = [
  "hub.access.view", "hub.placements.manage", "hub.google.create", "hub.google.archive", "hub.google.unarchive",
  "hub.google.move", "hub.entra.create", "hub.entra.delete",
];
const person = { ...colleague, storeIds: [store.id], entraCount: 1 };
const google = {
  id: "21b94bfa-ebcd-404a-a5ce-e4ce3ddca091", userId: person.id, displayName: person.name,
  email: person.email, provider: "google", state: "active", location: target.googlePath, verifiedForLogin: false,
  lastSeenAt: profile.joinedAt, missingSince: null,
};
const entra = {
  ...google, id: "3ca564a3-2873-4b61-b832-4d037595c694", upn: "jstone@tenant.example.test", userType: "Member",
  provider: "entra", location: target.entraOffice,
};
const accounts = "/#/users/" + person.id + "/accounts";
const receipt = { actorId: root.id, userId: person.id };
const change = {
  userId: person.id, revision: person.revision, accountRevision: person.accountRevision, expectedActorId: root.id,
};

function button(page: Page, name: string) {
  return page.getByRole("button", { name, exact: true });
}

async function setup(page: Page, { access = actions, data = catalog, people = [root, person] }: {
  access?: string[]; data?: Omit<typeof catalog, "domains"> & { domains: typeof catalog.domains | null }; people?: FixtureUser[];
} = {}) {
  const errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("console", message => {
    if (message.type() === "error" && /invalid regular expression|pattern attribute/i.test(message.text())) errors.push(message.text());
  });
  await page.route("**/api/me", route => route.fulfill({ json: { ...profile, actions: { global: access } } }));
  await page.route("**/api/access", route => route.fulfill({ json: data }));
  await mockUsers(page, people);
  await page.route("**/api/users/" + person.id + "/accounts?*", route => route.fulfill({ json: userPage([google, entra], 1) }));
  return errors;
}

async function fill(page: Page) {
  await page.getByLabel("First name").fill("Jordan");
  await page.getByLabel("Last name").fill("Stone");
  await page.getByLabel("Username").fill("J.Stone");
  await page.getByLabel("Temporary password").fill("Sample-Only.233");
}

for (const provider of ["google", "entra"]) {
  test("create " + provider + " user with the selected store revision", async ({ page }) => {
    await page.setViewportSize({ width: provider === "google" ? 320 : 850, height: 622 });
    const errors = await setup(page);
    await page.route("**/api/accounts", route => route.fulfill({ status: 201, json: receipt }));
    await page.goto("/#/users");
    await button(page, "Create user").click();
    const chooser = page.getByRole("combobox", { name: "Store", exact: true });
    await chooser.selectOption(second.id);
    await expect(page.getByText(alternate.googlePath)).toBeVisible();
    await button(page, "Microsoft Entra").click();
    await expect(chooser).toHaveValue("");
    await expect(chooser.getByText(/Honda/)).toHaveCount(0);
    if (provider === "google") await button(page, "Google Workspace").click();
    const save = button(page, provider === "google" ? "Create Google user" : "Create Entra user");
    await expect(save).toBeDisabled();
    await fill(page);
    await chooser.selectOption(store.id);
    await expect(page.getByText(provider === "google" ? target.googlePath : target.entraOffice, { exact: true })).toBeVisible();
    await fits(page);
    const request = page.waitForRequest("**/api/accounts");
    await save.click();
    await expect(page.getByText("User created", { exact: true })).toBeVisible();
    expect((await request).method()).toBe("POST");
    expect((await request).postDataJSON()).toEqual({
      expectedActorId: root.id, provider, domain: provider === "google" ? profile.domain : "tenant.example.test",
      username: "j.stone", givenName: "Jordan", familyName: "Stone", password: "Sample-Only.233",
      dealershipId: store.id, placementRevision: target.revision,
    });
    await expect(page.locator("input[type=password]")).toHaveCount(0);
    expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toContain("Sample-Only.233");
    await page.getByRole("link", { name: "Open accounts" }).click();
    await expect(page).toHaveURL(accounts);
    await expect(page.getByRole("heading", { level: 1, name: person.name })).toBeVisible();
    expect(errors).toEqual([]);
  });
}

test("first sync is required before collecting credentials or changing accounts", async ({ page }) => {
  await setup(page, { data: { ...catalog, domains: null } });
  await page.goto("/#/users");
  await button(page, "Create user").click();
  await expect(page.getByText("Sync the directory first")).toBeVisible();
  await expect(button(page, "Create Google user")).toBeDisabled();
  await button(page, "Microsoft Entra").click();
  await expect(button(page, "Create Entra user")).toBeDisabled();
  await expect(page.locator("input[type=password]")).toHaveCount(0);
  await page.getByRole("link", { name: /Set up store mappings/ }).click();
  await expect(page).toHaveURL("/#/locations");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.goto(accounts);
  await button(page, "Archive Google user").click();
  await expect(page.getByRole("dialog").getByRole("button", { name: "Archive Google user" })).toBeDisabled();
});

test("missing account domains affect only creation for that provider", async ({ page }) => {
  await setup(page, { data: { ...catalog, domains: catalog.domains.filter(item => item.provider === "entra") } });
  await page.goto("/#/users");
  await button(page, "Create user").click();
  await expect(button(page, "Microsoft Entra")).toHaveAttribute("aria-pressed", "true");
  await button(page, "Google Workspace").click();
  await expect(page.getByText("No Google domain found")).toBeVisible();
  await expect(page.locator("input[type=password]")).toHaveCount(0);
  await button(page, "Cancel").click();
  await page.goto(accounts);
  await button(page, "Archive Google user").click();
  await expect(page.getByRole("dialog").getByRole("button", { name: "Archive Google user" })).toBeEnabled();
});

test("choose a synced domain and reconfirm after the list changes", async ({ page }) => {
  const extra = "locations.example.test";
  const data = { ...catalog, domains: [...catalog.domains, { provider: "google", name: extra }] };
  const errors = await setup(page, { data });
  await page.route("**/api/accounts", route => route.fulfill({ status: 409, json: { error: "domain_changed" } }));
  await page.goto("/#/users");
  await button(page, "Create user").click();
  const choices = page.getByRole("combobox", { name: "Domain", exact: true });
  const submit = button(page, "Create Google user");
  await fill(page);
  await page.getByRole("combobox", { name: "Store", exact: true }).selectOption(store.id);
  await expect(choices).toHaveValue("");
  await expect(submit).toBeDisabled();
  await expect(choices.locator("option")).toHaveText(["Choose a domain", "@" + profile.domain, "@" + extra]);
  await choices.selectOption(extra);
  await expect(page.getByText("Primary email · j.stone@" + extra)).toBeVisible();
  await page.setViewportSize({ width: 320, height: 680 });
  await expect(submit).toBeInViewport({ ratio: 1 });
  for (const width of [320, 390, 500, 501, 768, 1024, 1440]) {
    await page.setViewportSize({ width, height: 620 });
    await fits(page);
  }
  const posted = page.waitForRequest("**/api/accounts");
  await submit.click();
  expect((await posted).postDataJSON().domain).toBe(extra);
  await expect(page.getByRole("alert")).toContainText("domain is no longer available");
  await expect(submit).toBeDisabled();
  await page.route("**/api/access", route => route.fulfill({ json: catalog }));
  await button(page, "Refresh stores").click();
  await expect(choices).toHaveCount(0);
  await expect(page.getByText("@" + profile.domain, { exact: true })).toBeVisible();
  await expect(submit).toBeDisabled();
  expect(errors).toEqual([]);
});

test("unconfirmed provider result prevents a second submission", async ({ page }) => {
  await setup(page, { access: ["hub.access.view", "hub.google.create"] });
  await page.route("**/api/accounts", route => route.fulfill({ status: 409, json: { error: "unconfirmed" } }));
  await page.goto("/#/users");
  await button(page, "Create user").click();
  await expect(button(page, "Microsoft Entra")).toHaveCount(0);
  await fill(page);
  await page.getByRole("combobox", { name: "Store", exact: true }).selectOption(store.id);
  const create = button(page, "Create Google user");
  await create.click();
  await expect(page.getByRole("alert")).toContainText("result is unknown");
  await expect(create).toBeDisabled();
  await button(page, "Cancel").click();
  await button(page, "Create user").click();
  await expect(page.getByLabel("Temporary password")).toHaveValue("");
});

for (const operation of [
  { kind: "archive", title: "Archive Google user", result: "Archived", state: "archived" },
  { kind: "unarchive", title: "Unarchive Google user", result: "Suspended", state: "suspended" },
  { kind: "move", title: "Move Google user", result: alternate.googlePath, state: "active" },
  { kind: "delete", title: "Delete Entra user", result: "Missing", state: "active" },
]) {
  test(operation.title + " confirms the account and refreshes provider status", async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 600 });
    const errors = await setup(page);
    const { kind, title, result, state } = operation;
    const archived = kind === "unarchive";
    const moved = kind === "move";
    const deleted = kind === "delete";
    const path = "**/api/users/" + person.id + "/accounts?*";
    const initial = [{ ...google, state: archived ? "archived" : "active" }, entra];
    await page.route(path, route => route.fulfill({ json: userPage(initial, 1) }));
    await page.goto(accounts);
    await button(page, title).click();
    const dialog = page.getByRole("dialog");
    const confirm = dialog.getByRole("button", { name: title, exact: true });
    await expect(dialog).toContainText(deleted ? entra.upn : person.email);
    if (deleted) {
      await expect(confirm).toBeDisabled();
      const typed = page.getByLabel("Type the user principal name to confirm");
      await typed.fill(person.email);
      await expect(confirm).toBeDisabled();
      await typed.fill(entra.upn);
    }
    if (moved) {
      await expect(confirm).toBeDisabled();
      await dialog.getByRole("combobox").selectOption(second.id);
      await expect(dialog).toContainText(alternate.googlePath);
    }
    await fits(page);
    await page.route(path, route => route.fulfill({ json: userPage([
      { ...google, state, location: moved ? alternate.googlePath : target.googlePath },
      { ...entra, missingSince: deleted ? profile.joinedAt : null },
    ], 1) }));
    await page.route("**/api/account-changes", route => route.fulfill({ json: receipt }));
    const request = page.waitForRequest("**/api/account-changes");
    await confirm.click();
    await expect(dialog).toHaveCount(0);
    await expect(page.getByRole("alert")).toBeVisible();
    await expect(page.getByText(result, { exact: true })).toBeVisible();
    expect((await request).postDataJSON()).toEqual({
      ...change, kind, accountId: deleted ? entra.id : google.id,
      ...deleted && { confirmedUpn: entra.upn },
      ...moved && { dealershipId: second.id, placementRevision: alternate.revision },
    });
    if (deleted) await expect(button(page, title)).toHaveCount(0);
    if (kind === "archive") await expect(button(page, "Unarchive Google user")).toBeVisible();
    expect(errors).toEqual([]);
  });
}

test("review controls stay together and deletion remains readable on phones", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 650 });
  await setup(page, { access: [...actions, "hub.accounts.manage"] });
  await page.route("**/api/accounts/*/matches?*", route => route.fulfill({ json: userPage([], 1) }));
  await page.goto(accounts);
  await button(page, "Review " + person.name).first().click();
  const close = button(page, "Close review for " + person.name);
  await expect(close).toBeVisible();
  for (const width of [320, 375, 376, 390, 501]) {
    await page.setViewportSize({ width, height: 650 });
    expect(await close.evaluate(el => el.getBoundingClientRect().top))
      .toBe(await button(page, "Archive Google user").evaluate(el => el.getBoundingClientRect().top));
  }
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
    const contrast = await button(page, "Delete Entra user").evaluate(el => {
      function luminance(rgb: string) {
        const [r, g, b] = (rgb.match(/\d+/g) ?? []).map(value => Number(value) / 255)
          .map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
        return 0.2126 * r + 0.7152 * g + 0.0722 * b;
      }
      let bg = el;
      while (bg.parentElement && getComputedStyle(bg).backgroundColor === "rgba(0, 0, 0, 0)") bg = bg.parentElement;
      const a = luminance(getComputedStyle(el).color);
      const b = luminance(getComputedStyle(bg).backgroundColor);
      return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
    });
    expect(contrast).toBeGreaterThanOrEqual(4.5);
  }
});

test("a viewer has no provider commands or mapping editor", async ({ page }) => {
  await setup(page, { access: ["hub.access.view"] });
  await page.goto(accounts);
  await expect(page.getByText(target.googlePath)).toBeVisible();
  await expect(page.getByRole("button", { name: /Google user|Entra user/ })).toHaveCount(0);
  await nav(page, "Users").click();
  await expect(page.getByRole("table")).toBeVisible();
  await expect(button(page, "Create user")).toHaveCount(0);
  await nav(page, "Locations").click();
  await expect(page.getByText(target.entraOffice)).toBeVisible();
  await expect(page.getByRole("button", { name: /Map store/ })).toHaveCount(0);
});

test("save verified mapping and use its new revision in the creation dialog", async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 664 });
  const errors = await setup(page, { data: { ...catalog, placements: [] } });
  const saved = { ...target, revision: 1 };
  await page.route("**/api/placements", route => route.fulfill({ json: route.request().method() === "POST" ? saved :
    { actorId: root.id, google: [target.googlePath], entra: [target.entraOffice],
      pairs: [{ googlePath: target.googlePath, entraOffice: target.entraOffice, users: 3 }] } }));
  await page.goto("/#/locations");
  await button(page, "Map store Findlay / Toyota").click();
  await page.getByLabel("Google organizational unit").fill("/Draft");
  await button(page, "Compare linked accounts").click();
  await expect(button(page, "Save mapping")).toHaveCount(0);
  await button(page, "Back to mapping").click();
  await expect(page.getByLabel("Google organizational unit")).toHaveValue("/Draft");
  await button(page, "Compare linked accounts").click();
  const filter = page.getByLabel("Search units and offices");
  await filter.fill("unknown");
  await expect(page.getByText("No matching pairs")).toBeVisible();
  await filter.fill("toyota");
  await page.getByRole("button", { name: /Toyota.*3 linked users/ }).click();
  await expect(page.getByLabel("Google organizational unit")).toHaveValue(target.googlePath);
  await expect(page.getByLabel("Entra office location")).toHaveValue(target.entraOffice);
  await expect(page.getByRole("checkbox")).not.toBeChecked();
  await button(page, "Save mapping").click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.getByRole("checkbox").check();
  await fits(page);
  const request = page.waitForRequest(r => r.url().endsWith("/api/placements") && r.method() === "POST");
  await button(page, "Save mapping").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect((await request).postDataJSON()).toEqual({ ...target, revision: 0, expectedActorId: root.id });
  await nav(page, "Users").click();
  await button(page, "Create user").click();
  await fill(page);
  await page.getByRole("combobox", { name: "Store", exact: true }).selectOption(store.id);
  await page.route("**/api/accounts", route => route.fulfill({ status: 409, json: { error: "placement_changed" } }));
  const create = page.waitForRequest("**/api/accounts");
  await button(page, "Create Google user").click();
  await expect(page.getByRole("alert")).toContainText("store mapping changed");
  expect((await create).postDataJSON().placementRevision).toBe(saved.revision);
  await expect(button(page, "Create Google user")).toBeDisabled();
  await page.route("**/api/access", route => route.fulfill({ json: catalog }));
  await button(page, "Refresh stores").click();
  await expect(page.getByRole("combobox", { name: "Store", exact: true })).toHaveValue("");
  await expect(page.getByLabel("Username")).toHaveValue("j.stone");
  expect(errors).toEqual([]);
});

test("recheck destinations after editing or loading another operator's store mapping", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 600 });
  const errors = await setup(page);
  const latest = { ...target, googlePath: "/Updated/Toyota", revision: target.revision + 1 };
  const requests: unknown[] = [];
  await page.route("**/api/placements", route => {
    if (route.request().method() === "GET") {
      return route.fulfill({ json: { actorId: root.id, google: [latest.googlePath], entra: [], pairs: [] } });
    }
    requests.push(route.request().postDataJSON());
    return route.fulfill({ status: 409, json: { error: "placement_changed" } });
  });
  await page.goto("/#/locations");
  await button(page, "Map store Findlay / Toyota").click();
  const check = page.getByRole("checkbox");
  const path = page.getByLabel("Google organizational unit");
  await check.check();
  await path.fill("/Edited/Toyota");
  await expect(check).not.toBeChecked();
  await check.check();
  await button(page, "Save mapping").click();
  await expect(button(page, "Save mapping")).toBeDisabled();
  await expect(page.getByRole("alert")).toContainText("store mapping changed");
  expect(requests).toEqual([{ ...target, expectedActorId: root.id, googlePath: "/Edited/Toyota" }]);
  await page.route("**/api/access", route => route.fulfill({ json: { ...catalog, placements: [latest] } }));
  await button(page, "Refresh mapping").click();
  await expect(path).toHaveValue(latest.googlePath);
  await expect(check).not.toBeChecked();
  await expect(page.getByRole("alert")).toHaveCount(0);
  await fits(page);
  expect(errors).toEqual([]);
});

test("jump, resize, search and refine the directory on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 568 });
  const people: FixtureUser[] = Array.from({ length: 118 }, (_, i) => ({
    ...person, id: person.id.slice(0, -3) + String(i).padStart(3, "0"), name: "Jordan " + i, statuses: i % 2 === 1 ? [{ state: "archived", count: 1 }] : [],
  }));
  await setup(page, { people });
  await page.goto("/#/users");
  const number = page.getByRole("spinbutton", { name: "Page number" });
  await number.fill("11");
  await number.press("Enter");
  await expect(page.getByText("Jordan 100", { exact: true })).toBeVisible();
  await page.getByLabel("Users per page").selectOption("100");
  await expect(page.getByText("Jordan 99", { exact: true })).toBeVisible();
  await expect(number).toHaveValue("1");
  await fits(page);
  await page.keyboard.press("/");
  await expect(page.getByLabel("Filter by name or email")).toBeFocused();
  await page.keyboard.type("Jordan 11");
  await expect(page.getByText("9 matching users")).toBeVisible();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("link", { name: "Accounts for Jordan 11", exact: true })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("link", { name: "Accounts for Jordan 110" })).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("ArrowUp");
  await expect(page.getByLabel("Filter by name or email")).toBeFocused();
  await button(page, "Filters").click();
  await page.getByLabel("Filter by store").selectOption(store.id);
  await page.getByLabel("Filter by account status").selectOption("archived");
  await expect(page.getByText("5 matching users")).toBeVisible();
  await button(page, "Filters").click();
  await expect(button(page, "Filters")).toContainText("(2)");
  await button(page, "Clear filters").click();
  await expect(page.getByText("Jordan 99", { exact: true })).toBeVisible();
  await fits(page);
});

test("long identities, domains and destinations fit across layout boundaries", async ({ page }) => {
  test.setTimeout(90_000);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  const word = "Dealership".repeat(9);
  const path = "/Stores/" + word + "/" + word;
  const email = "worker.".repeat(7) + "1@" + "tenant.".repeat(6) + "example.test";
  const entry = { ...person, name: word, email, grants: [{ role: "sales_manager", scope: { kind: "dealership", id: store.id } }] } satisfies FixtureUser;
  const data = {
    ...catalog, rooftops: [{ id: rooftopId, name: word }], dealerships: [{ ...store, name: word }],
    placements: [{ ...target, googlePath: path, entraOffice: word }], domains: [{ provider: "google", name: email.split("@")[1] }],
  };
  const errors = await setup(page, { access: [...actions, "hub.grants.replace"], data, people: [entry] });
  const screens = [320, 359, 360, 361, 370, 371, 374, 375, 376, 440, 500, 501, 560, 561, 667, 740, 741,
    767, 768, 820, 940, 959, 960, 961, 1023, 1024, 1199, 1200, 1366, 1536, 1920, 2560];
  const issues: string[] = [];
  const measure = async (name: string) => {
    await page.evaluate(async () => {
      await document.fonts.ready;
      await Promise.allSettled(document.getAnimations().filter(a => a.effect?.getComputedTiming().iterations === 1).map(a => a.finished));
    });
    for (const width of screens) {
      await page.setViewportSize({ width, height: width < 550 ? 568 : 720 });
      const clipped = await page.evaluate(() => {
        const containers = [document.documentElement, ...document.querySelectorAll(
          'main, .panel, header, .site li, .grant, .providers, .person, .form-actions, .form-pair, .destination-detail, .confirm-target, [role="dialog"], button, .detail-links'
        )];
        return containers.filter(el => el.clientWidth > 0 && el.scrollWidth - el.clientWidth > 2).map(el =>
          (el.getAttribute("aria-label") || el.getAttribute("class") || el.tagName) + " +" + (el.scrollWidth - el.clientWidth) + " " + el.textContent?.slice(0,20));
      });
      if (clipped.length) issues.push(name + " " + width + " " + clipped.join(", "));
    }
  };
  await page.goto("/#/users");
  await expect(page.getByRole("table")).toBeVisible();
  await measure("directory");
  await button(page, "Create user").click();
  await page.getByRole("combobox", { name: "Store", exact: true }).selectOption(store.id);
  await expect(page.getByText(path)).toBeVisible();
  await measure("create");
  await page.setViewportSize({ width: 740, height: 360 });
  await button(page, "Create Google user").scrollIntoViewIfNeeded();
  await expect(button(page, "Create Google user")).toBeInViewport();
  await button(page, "Cancel").click();
  await page.route("**/api/users/" + person.id + "/accounts?*", route => route.fulfill({ json: userPage([
    { ...google, displayName: word, email, location: path }, { ...entra, upn: email, location: word },
  ], 1) }));
  await page.goto(accounts);
  await expect(button(page, "Delete Entra user")).toBeVisible();
  await measure("accounts");
  await button(page, "Delete Entra user").click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await measure("delete");
  await button(page, "Cancel").click();
  await page.getByRole("navigation", { name: "User details" }).getByRole("link", { name: /Permissions/ }).click();
  await expect(page.getByRole("heading", { name: "Scope guide" })).toBeVisible();
  await measure("permissions");
  await nav(page, "Locations").click();
  const map = page.getByRole("button", { name: /^Map store/ });
  await expect(map).toBeVisible();
  await measure("locations");
  await page.route("**/api/placements", route => route.fulfill({ json: { actorId: root.id, google: [path], entra: [word], pairs: [{ googlePath: path, entraOffice: word, users: 1 }] } }));
  await map.click();
  await expect(button(page, "Compare linked accounts")).toBeVisible();
  await measure("mapping");
  await button(page, "Compare linked accounts").click();
  await expect(page.getByText("1 linked user")).toBeVisible();
  await measure("linked destinations");
  expect(errors).toEqual([]);
  expect(issues).toEqual([]);
});
