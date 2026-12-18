// Wiki screenshot capture for the guided ingredient-nutrition flow (LEN-230).
// Uses realistic fixtures — a real-brand product and real ingredient names —
// unlike the len233/len234 proof scripts whose fixture names are test-shaped.
//   node tools/wiki-shots/len230-wiki-shots.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len230-wiki";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";
mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const res = await ctx.get(`${ISSUER}/token?sub=e2e-user-1&email=e2e%40example.com&name=E2E%20User`);
const { id_token } = await res.json();

async function gql(query, variables = {}) {
  const r = await ctx.post(`${BASE}/graphql`, {
    headers: { Authorization: `Bearer ${id_token}` },
    data: { query, variables },
  });
  const body = await r.json();
  if (body.errors) throw new Error(`graphql: ${JSON.stringify(body.errors).slice(0, 300)}`);
  return body.data;
}

// -- The enriched demo catalog already carries the real "Manischewitz Matzo
// Meal" branded row; give it a realistic panel (matzo meal genuinely runs
// ~395 kcal / 9.8 g protein per 100 g) so the popup has something to copy.
const { execSync } = await import("node:child_process");
const psql = (sql) => execSync(`docker exec lena2shots-db-1 psql -U lena -d lena -t -A -c "${sql}"`).toString().trim();
const itemId = psql("SELECT item_id FROM inventory.item WHERE name = 'Manischewitz Matzo Meal' LIMIT 1");
if (!itemId) throw new Error("expected the enriched catalog row 'Manischewitz Matzo Meal'");
console.log("using real catalog product:", itemId);
const nutrientTypes = await gql(`{ nutrientTypes { id name } }`);
const nid = Object.fromEntries(nutrientTypes.nutrientTypes.map((n) => [n.name, n.id]));
await gql(`mutation($id: ID!, $entries: [ItemNutrientEntryInput!]!) { setItemNutrients(itemId: $id, entries: $entries) { id } }`, {
  id: itemId,
  entries: [
    { nutrientId: nid["Calories"], amount: 395 },
    { nutrientId: nid["Protein"], amount: 9.8 },
    { nutrientId: nid["Carbohydrates"], amount: 82 },
  ],
});
console.log("product nutrients set");

const recipes = (await gql(`{ recipes(page: 1, pageSize: 5) { items { id name } } }`)).recipes.items;
if (!recipes.length) throw new Error("no recipes — run seed_demo.py first");
const recipe = recipes[0];

const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await context.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
const page = await context.newPage();

async function openEditor() {
  await page.goto(`${BASE}/member/recipes/${recipe.id}`, { waitUntil: "domcontentloaded" });
  await page.getByRole("button", { name: "Nutrition" }).waitFor({ timeout: 60000 });
  await page.waitForTimeout(1200);
}

async function createIngredient(name) {
  const box = page.getByLabel("Ingredient").first();
  await box.click();
  await box.fill(name);
  const opt = page.getByRole("option", { name: `Create "${name}"` });
  await opt.waitFor({ timeout: 10000 });
  await opt.click();
}

// -- Shot 1: popup offers a real branded product for a freshly minted ingredient.
await openEditor();
await createIngredient("matzo meal");
await page.waitForTimeout(2500);
await page.screenshot({ path: `${OUT}/debug-after-create.png` });
await page.getByText("Nutrition data for matzo meal").waitFor({ timeout: 15000 });
await page.getByText("Manischewitz Matzo Meal").waitFor({ timeout: 15000 });
await page.waitForTimeout(600);
await page.screenshot({ path: `${OUT}/ingredient-nutrition-popup.png` });
console.log("shot: ingredient-nutrition-popup");

// Pick it — the success state confirms the copy.
await page.getByText("Manischewitz Matzo Meal").click();
await page.waitForTimeout(1200);
await page.screenshot({ path: `${OUT}/ingredient-nutrition-popup-picked.png` });
console.log("shot: ingredient-nutrition-popup-picked");
// Close whatever remains of the dialog chain.
await page.keyboard.press("Escape");
await page.waitForTimeout(600);
await page.keyboard.press("Escape");
await page.waitForTimeout(600);

// -- Shot 2/3: no product matches → manual entry window.
await openEditor();
await createIngredient("baharat");
await page.getByText("Nutrition data for baharat").waitFor({ timeout: 15000 });
await page.getByText(/No products match/).waitFor({ timeout: 15000 });
await page.waitForTimeout(500);
await page.screenshot({ path: `${OUT}/ingredient-nutrition-no-match.png` });
console.log("shot: ingredient-nutrition-no-match");

await page.getByRole("button", { name: "Enter nutrition manually" }).click();
await page.getByText("Nutrition for baharat").waitFor({ timeout: 10000 });
const dialog = page.getByRole("dialog").last();
const nutrientInputs = dialog.getByRole("combobox");
const amountInputs = dialog.getByLabel("Amount");
await nutrientInputs.first().click();
await nutrientInputs.first().fill("Calories");
await page.getByRole("option", { name: "Calories" }).first().click();
await amountInputs.first().fill("375");
await dialog.getByRole("button", { name: "Add nutrient" }).click();
await nutrientInputs.nth(1).click();
await nutrientInputs.nth(1).fill("Protein");
await page.getByRole("option", { name: "Protein" }).first().click();
await amountInputs.nth(1).fill("12");
await page.waitForTimeout(400);
await page.screenshot({ path: `${OUT}/ingredient-nutrition-manual.png` });
console.log("shot: ingredient-nutrition-manual");
await dialog.getByRole("button", { name: "Save nutrition" }).click();
await page.waitForTimeout(1200);

await browser.close();
console.log("done — wiki shots captured with realistic fixtures");
