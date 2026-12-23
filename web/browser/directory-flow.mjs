import { chromium, expect } from "@playwright/test";

const origin = new URL(process.argv[2]);
if (origin.protocol !== "http:" || origin.hostname !== "127.0.0.1") throw new Error("Local test server required");
const browser = await chromium.launch();
const page = await browser.newPage({ serviceWorkers: "block", viewport: { width: 1240, height: 800 } });
try {
  page.setDefaultTimeout(7500);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    const path = new URL(response.url()).pathname;
    if (response.status() >= 400 && !(path === "/api/me" && response.status() === 401)) {
      errors.push(response.status() + " " + path);
      console.error(response.status(), path);
    }
  });
  await page.route("**/*", route =>
    new URL(route.request().url()).origin === origin.origin ? route.continue() : route.abort());

  const dialog = page.getByRole("dialog");
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const link = name => page.getByRole("link", { name, exact: true });
  const users = page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Users" });
  const combo = name => page.getByRole("combobox", { name, exact: true });
  const visible = text => expect(page.getByText(text, { exact: true })).toBeVisible();
  const submit = async name => {
    await button(name, dialog).click();
    await expect(dialog).toHaveCount(0);
  };
  const create = async provider => {
    await users.click();
    await button("Create user").click();
    if (provider === "Entra") await button("Microsoft Entra").click();
    await page.getByLabel("First name").fill("Jordan");
    await page.getByLabel("Last name").fill("Stone");
    await page.getByLabel("Username").fill("J.Stone");
    await combo("Store").selectOption({ label: "Findlay / Toyota" });
    await page.getByLabel("Temporary password").fill("LocalTestValue2!");
    await button("Create " + provider + " user").click();
    await link("Open accounts").click();
    await expect(page.getByRole("heading", { level: 1, name: "Jordan Stone" })).toBeVisible();
  };

  await page.goto(origin.href);
  await link("Sign in with Google").click();
  await link("Locations").waitFor();
  const actor = await page.getByRole("heading", { level: 1 }).innerText();
  await link("Locations").click();
  await button("Add dealership").click();
  await combo("Parent rooftop").selectOption({ label: "Findlay" });
  await page.getByLabel("Dealership name").fill("Honda");
  await submit("Register dealership");
  await button("Map store Findlay / Honda").click();
  await page.getByLabel("Google organizational unit").fill("/Stores/Findlay Honda");
  await page.getByRole("checkbox").check();
  await submit("Save mapping");

  await create("Google");
  await visible("/Stores/Findlay Toyota");
  await visible("Findlay / Toyota");
  await button("Move Google user").click();
  await combo("Store").selectOption({ label: "Findlay / Honda" });
  await submit("Move Google user");
  await visible("/Stores/Findlay Honda");
  await visible("Findlay / Honda");
  await button("Archive Google user").click();
  await submit("Archive Google user");
  await visible("Archived");
  await button("Unarchive Google user").click();
  await submit("Unarchive Google user");
  await visible("Active");
  await button("Review Jordan Stone").click();
  await button("History").click();
  await expect(page.getByText("By " + actor + " ·")).toHaveCount(4);
  for (const title of ["Account created", "Organizational unit changed", "Google user archived", "Google user unarchived"]) {
    await visible(title);
  }

  await page.setViewportSize({ width: 375, height: 700 });
  await page.getByRole("link", { name: /^Permissions/ }).click();
  await button("Add grant").click();
  await combo("Role").selectOption({ label: "Sales Manager" });
  await combo("Scope").selectOption({ label: "Dealership · Findlay / Honda" });
  await button("Save grants").click();
  await visible("Grants saved.");

  await create("Entra");
  await visible("Findlay Toyota");
  await button("Review Jordan Stone").click();
  await button("Link to Jordan Stone").click();
  await submit("Confirm link");
  await visible("/Stores/Findlay Honda");
  await button("Delete Entra user").click();
  await page.getByLabel("Type the user principal name to confirm").fill("j.stone@example.test");
  await submit("Delete Entra user");
  await visible("Missing");

  await users.click();
  await page.getByLabel("Filter by name or email").fill("J.Stone");
  await button("Filters").click();
  await combo("Filter by account status").selectOption({ label: "Missing" });
  await visible("1 matching user");
  await expect(page.getByRole("table").getByText("Sales Manager", { exact: true })).toBeVisible();
  await expect(page.getByRole("table").getByText("Dealership · Findlay / Honda", { exact: true })).toBeVisible();
  await link("Accounts for Jordan Stone").click();
  await visible("Active");
  await visible("Missing");
  await expect(button("Delete Entra user")).toHaveCount(0);
  await button("Sign out").click();
  await expect(link("Sign in with Google")).toBeVisible();
  expect(errors).toEqual([]);
} catch (error) {
  console.error((await page.locator("body").innerText()).slice(-1400));
  throw error;
} finally {
  await browser.close();
}
