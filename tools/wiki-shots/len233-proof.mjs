// LEN-233 proof capture: guided nutrition popup after inline ingredient creation.
//   node tools/wiki-shots/len233-proof.mjs
// Requires the lena2shots stack seeded with seed_demo.py plus the len233
// fixture rows (see tools/wiki-shots/len233_seed.sql).
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len233-proof";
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

// Resolve a demo recipe to edit.
const rr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { recipes(page: 1, pageSize: 5) { items { id name } } }` },
});
const recipes = (await rr.json()).data?.recipes?.items ?? [];
if (!recipes.length) throw new Error("no recipes — run seed_demo.py first");
const recipeId = recipes[0].id;
console.log("recipe:", recipeId, recipes[0].name);

await page.goto(`${BASE}/member/recipes/${recipeId}`, { waitUntil: "domcontentloaded" });
await page.getByRole("button", { name: "Nutrition" }).waitFor({ timeout: 60000 });
await page.waitForTimeout(1200);

// Helper: mint an ingredient inline in the recipe editor's first ingredient picker.
async function mintInline(name) {
  const box = page.getByLabel("Ingredient").first();
  await box.click();
  await box.fill(name);
  const opt = page.getByRole("option", { name: `Create "${name}"` });
  await opt.waitFor({ timeout: 10000 });
  await opt.click();
}

// -- Branch: no-match-with-items — "len233 matzo meal" has a seeded product.
await mintInline("len233 matzo meal");
await page.getByText("Nutrition data for len233 matzo meal").waitFor({ timeout: 15000 });
await page.getByText("LEN233 Matzo Meal Product").waitFor({ timeout: 15000 });
await page.waitForTimeout(600);
await page.screenshot({ path: `${OUT}/01-popup-with-items.png` });
console.log("shot: 01-popup-with-items");

// Pick the product — panel copies, success state shows.
await page.getByText("LEN233 Matzo Meal Product").click();
await page.getByText(/nutrient values copied onto len233 matzo meal/).waitFor({ timeout: 15000 });
await page.waitForTimeout(400);
await page.screenshot({ path: `${OUT}/02-pick-success.png` });
console.log("shot: 02-pick-success");
await page.getByRole("button", { name: "Done" }).click();
await page.waitForTimeout(400);

// -- Branch: no-match-at-all — a name no product matches.
await mintInline("len233 zzz unobtainium");
await page.getByText("Nutrition data for len233 zzz unobtainium").waitFor({ timeout: 15000 });
await page.getByText(/No products match/).waitFor({ timeout: 15000 });
await page.waitForTimeout(600);
await page.screenshot({ path: `${OUT}/03-popup-no-matches.png` });
console.log("shot: 03-popup-no-matches");
await page.getByRole("button", { name: "Skip for now" }).click();
await page.waitForTimeout(400);

// -- Branch: direct hit — "len233 quinoa" canonicalizes onto a seeded USDA
// row, nutrition attaches at creation, no popup ever opens.
await mintInline("len233 quinoa");
await page.waitForTimeout(2500);
const dialogVisible = await page.getByText(/Nutrition data for len233 quinoa/).isVisible().catch(() => false);
if (dialogVisible) throw new Error("direct-hit branch wrongly opened the popup");
console.log("direct-hit: no popup opened (correct)");
await page.screenshot({ path: `${OUT}/04-direct-hit-no-popup.png` });
console.log("shot: 04-direct-hit-no-popup");

await browser.close();
console.log("done");
