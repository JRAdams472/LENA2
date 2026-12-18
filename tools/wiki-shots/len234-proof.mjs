// LEN-234 proof capture: manual nutrient entry end-to-end.
//   node tools/wiki-shots/len234-proof.mjs
// Creates an ingredient with no branded matches, enters nutrition manually,
// then proves the values count in the recipe editor's nutrition dialog.
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len234-proof";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";
mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const res = await ctx.get(`${ISSUER}/token?sub=e2e-user-1&email=e2e%40example.com&name=E2E%20User`);
const { id_token } = await res.json();

const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await context.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
const page = await context.newPage();

const rr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { recipes(page: 1, pageSize: 5) { items { id name servings } } }` },
});
const recipes = (await rr.json()).data?.recipes?.items ?? [];
if (!recipes.length) throw new Error("no recipes — run seed_demo.py first");
const recipe = recipes[0];
console.log("recipe:", recipe.id, recipe.name, "servings:", recipe.servings);

await page.goto(`${BASE}/member/recipes/${recipe.id}`, { waitUntil: "domcontentloaded" });
await page.getByRole("button", { name: "Nutrition" }).waitFor({ timeout: 60000 });
await page.waitForTimeout(1200);

// Baseline calories per serving from the editor's nutrition dialog.
async function readCalories() {
  await page.getByRole("button", { name: "Nutrition" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByText(/kcal/).first().waitFor({ timeout: 15000 });
  await page.waitForTimeout(500);
  const text = await dialog.innerText();
  const m = text.match(/([\d,.]+)\s*kcal/);
  if (m) m[1] = m[1].replace(/,/g, "");
  const close = dialog.getByRole("button", { name: /close|done/i }).first();
  if (await close.count()) await close.click(); else await page.keyboard.press("Escape");
  await page.waitForTimeout(400);
  return m ? Number(m[1]) : null;
}
const before = await readCalories();
console.log("baseline calories per serving:", before);

// -- Create the ingredient inline; no branded item matches it.
const box = page.getByLabel("Ingredient").first();
await box.click();
await box.fill("len234 handmix");
const opt = page.getByRole("option", { name: 'Create "len234 handmix"' });
await opt.waitFor({ timeout: 10000 });
await opt.click();

// Popup opens on the no-nutrition path; empty search, manual entry offered.
await page.getByText("Nutrition data for len234 handmix").waitFor({ timeout: 15000 });
await page.getByText(/No products match/).waitFor({ timeout: 15000 });
await page.waitForTimeout(500);
await page.screenshot({ path: `${OUT}/01-popup-manual-offered.png` });
console.log("shot: 01-popup-manual-offered");

// -- Open the manual window and enter calories + protein.
await page.getByRole("button", { name: "Enter nutrition manually" }).click();
await page.getByText("Nutrition for len234 handmix").waitFor({ timeout: 10000 });

const dialog = page.getByRole("dialog").last();
// Autocomplete inputs are comboboxes — getByLabel double-matches per row.
const nutrientInputs = dialog.getByRole("combobox");
const amountInputs = dialog.getByLabel("Amount");
await nutrientInputs.first().click();
await nutrientInputs.first().fill("Calories");
await page.getByRole("option", { name: "Calories" }).first().waitFor({ timeout: 8000 });
await page.getByRole("option", { name: "Calories" }).first().click();
await amountInputs.first().fill("395");
await dialog.getByRole("button", { name: "Add nutrient" }).click();
await nutrientInputs.nth(1).click();
await nutrientInputs.nth(1).fill("Protein");
await page.getByRole("option", { name: "Protein" }).first().waitFor({ timeout: 8000 });
await page.getByRole("option", { name: "Protein" }).first().click();
await amountInputs.nth(1).fill("9.8");
await page.waitForTimeout(400);
await page.screenshot({ path: `${OUT}/02-manual-entry-filled.png` });
console.log("shot: 02-manual-entry-filled");

await dialog.getByRole("button", { name: "Save nutrition" }).click();
await page.waitForTimeout(1500);

// -- Add a line: servings*100 grams → exactly 395 kcal per serving expected.
const grams = recipe.servings * 100;
await page.getByLabel("Portion").first().fill(String(grams));
await page.getByLabel("Unit").first().fill("gram");
await page.getByRole("button", { name: "Add ingredient" }).click();
await page.waitForTimeout(1500);
await page.screenshot({ path: `${OUT}/03-line-added.png` });
console.log("shot: 03-line-added");

// -- The nutrition dialog now counts the hand-entered values.
const after = await readCalories();
console.log("after calories per serving:", after);
if (before === null || after === null) throw new Error("could not read calories");
const delta = after - before;
console.log(`delta: ${delta} kcal per serving (expect 395)`);
if (Math.abs(delta - 395) > 1) throw new Error(`expected +395 kcal/serving, got ${delta}`);

await page.getByRole("button", { name: "Nutrition" }).click();
const nd = page.getByRole("dialog");
await nd.getByText(/kcal/).first().waitFor({ timeout: 15000 });
await page.waitForTimeout(600);
await page.screenshot({ path: `${OUT}/04-nutrition-dialog-counts-it.png` });
console.log("shot: 04-nutrition-dialog-counts-it");

await browser.close();
console.log("done — manual entry counts in the recipe nutrition dialog");
