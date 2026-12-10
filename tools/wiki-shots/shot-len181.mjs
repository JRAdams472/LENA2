// LEN-181 proof screenshots: unified confirm model, favorite stars,
// quantity steppers, event time input, grocery generate copy,
// dashboard restock add-to-list.
//
//   node tools/wiki-shots/shot-len181.mjs
//
// Run against the lena2shots e2e stack (see capture.mjs header).

import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "wiki-shots";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";

mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const res = await ctx.get(
  `${ISSUER}/token?sub=e2e-user-1&email=e2e%40example.com&name=E2E%20User`
);
const { id_token } = await res.json();

const browser = await chromium.launch();
const context = await browser.newContext({
  viewport: { width: 1440, height: 900 },
  deviceScaleFactor: 2,
});
await context.addInitScript(
  (t) => window.localStorage.setItem("lena_id_token", t),
  id_token
);
const page = await context.newPage();

async function go(path, waitText) {
  await page.goto(`${BASE}${path}`, { waitUntil: "domcontentloaded" });
  if (waitText) {
    await page.getByText(waitText, { exact: false }).first().waitFor({ timeout: 60000 });
  }
  await page.waitForTimeout(1200);
}

async function snap(name) {
  await page.screenshot({ path: `${OUT}/${name}.png`, fullPage: false });
  console.log("shot:", name);
}

async function attempt(name, fn) {
  try {
    await fn();
  } catch (e) {
    console.log("shot failed:", name, "-", String(e).slice(0, 200));
  }
}

// 1. Pantry: inline quantity steppers + labeled filter switches.
await attempt("len181-pantry-steppers", async () => {
  await go("/member/items", "Items");
  await snap("len181-pantry-steppers");
});

// 2. Items: unified favorite star column.
if (!process.env.ONLY_FIX) await attempt("len181-items-favorites", async () => {
  await go("/member/inventory/items", "Items");
  await snap("len181-items-favorites");
});

// 3. Recipes: star column + Details/Manage edit semantics.
if (!process.env.ONLY_FIX) await attempt("len181-recipes-favorites", async () => {
  await go("/member/recipes", "Herb Roast Chicken");
  await snap("len181-recipes-favorites");
});

// 4. Wine bottles: stars + +/- steppers.
if (!process.env.ONLY_FIX) await attempt("len181-bottles-favorites", async () => {
  await go("/member/wine/bottles", "Bottles");
  await snap("len181-bottles-favorites");
});

// 5. Unified confirm dialog: open a delete confirmation on recipes.
if (!process.env.ONLY_FIX) await attempt("len181-confirm-dialog", async () => {
  await go("/member/recipes", "Herb Roast Chicken");
  const row = page.getByText("Garlic Butter Pasta").first();
  const tr = row.locator("xpath=ancestor::tr[1]");
  if ((await tr.count()) > 0) {
    await tr.locator('[data-testid="row-delete-button"]').click();
  } else {
    await page.locator('[data-testid="row-delete-button"]').first().click();
  }
  await page.getByRole("dialog").waitFor({ timeout: 10000 });
  await page.waitForTimeout(400);
  await snap("len181-confirm-dialog");
  await page.getByRole("button", { name: "Cancel" }).click();
});

// 6. Event detail: time input instead of the 96-option select.
if (!process.env.ONLY_FIX) await attempt("len181-event-time-input", async () => {
  await go("/member/events", "Events");
  // open the first event
  const link = page.locator('a[href*="/member/events/"]').first();
  await link.click();
  await page.waitForTimeout(1500);
  // open the edit dialog if present
  const editBtn = page.getByRole("button", { name: /^edit$/i }).first();
  if (await editBtn.isVisible().catch(() => false)) {
    await editBtn.click();
    await page.getByRole("dialog").waitFor({ timeout: 10000 });
    await page.waitForTimeout(400);
  }
  await snap("len181-event-time-input");
});

// 7. Dashboard: restock rows with add-to-list actions. Seed the
// below-minimum engagement state the suggestion query needs first.
async function gql(query, variables = {}) {
  const r = await ctx.post(`${BASE}/graphql`, {
    headers: { Authorization: `Bearer ${id_token}` },
    data: { query, variables },
  });
  const body = await r.json();
  if (body.errors) throw new Error(JSON.stringify(body.errors));
  return body.data;
}
for (const kw of ["milk", "flour", "butter"]) {
  const hit = await gql(
    `query ($s: String) { items(page: 1, pageSize: 5, search: $s) { items { id name } } }`,
    { s: kw }
  ).then((d) => d.items.items.find((i) => new RegExp(kw, "i").test(i.name)));
  if (!hit) continue;
  await gql(
    `mutation ($itemId: ID!, $minQty: Float) {
      adjustUserItem(itemId: $itemId, quantity: 0, minQty: $minQty) { id }
    }`,
    { itemId: hit.id, minQty: 2 }
  );
  await gql(
    `mutation ($id: ID!) { recordSelection(entityType: item, entityId: $id) }`,
    { id: hit.id }
  );
}
await attempt("len181-dashboard-restock", async () => {
  await go("/member", "Time to restock");
  await snap("len181-dashboard-restock");
});

// 8. Grocery lists: Generate dialog copy.
if (!process.env.ONLY_FIX) await attempt("len181-grocery-generate", async () => {
  await go("/member/grocery-lists", "Grocery Lists");
  await page.getByRole("button", { name: "Create", exact: true }).click();
  await page.getByRole("dialog").waitFor({ timeout: 10000 });
  await page.waitForTimeout(400);
  await snap("len181-grocery-generate");
  await page.keyboard.press("Escape");
});

// 9. Meal plan detail: Create Grocery List copy.
if (!process.env.ONLY_FIX) await attempt("len181-mealplan-grocery-copy", async () => {
  await go("/member/meal-plans", "Meal Plans");
  const link = page.locator('a[href*="/member/meal-plans/"]').first();
  await link.click();
  await page.getByRole("button", { name: /create grocery list/i }).waitFor({ timeout: 60000 });
  await page.waitForTimeout(1000);
  await snap("len181-mealplan-grocery-copy");
});

await browser.close();
console.log("done");
