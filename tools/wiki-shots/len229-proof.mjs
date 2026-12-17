// LEN-229 proof capture: nutrition dialog inside the recipe editor.
//   node tools/wiki-shots/len229-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len229-proof";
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

// Resolve a recipe with ingredients.
const pr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { recipes(page: 1, pageSize: 10) { items { id name } } }` },
});
const recipes = (await pr.json()).data?.recipes?.items ?? [];
if (!recipes.length) throw new Error("no recipes — run seed_demo.py first");
const recipe = recipes[0];
console.log("recipe:", recipe.id, recipe.name);

await page.goto(`${BASE}/member/recipes/${recipe.id}`, { waitUntil: "domcontentloaded" });
await page.getByText("Ingredients").first().waitFor({ timeout: 60000 });
await page.waitForTimeout(1500);

// 1. The summary card with the Nutrition button beside the servings line.
await page.screenshot({ path: `${OUT}/01-editor-nutrition-button.png` });
console.log("shot: 01-editor-nutrition-button");

// 2. Open the nutrition dialog.
await page.getByRole("button", { name: "Show nutrition per serving" }).click();
await page.getByText("Nutrition per serving").waitFor({ timeout: 15000 });
await page.waitForTimeout(1000);
await page.screenshot({ path: `${OUT}/02-nutrition-dialog.png` });
console.log("shot: 02-nutrition-dialog");
await page.getByRole("button", { name: "Close", exact: true }).click();

// 3. Mobile viewport: dialog goes full-screen.
await page.setViewportSize({ width: 390, height: 844 });
await page.goto(`${BASE}/member/recipes/${recipe.id}`, { waitUntil: "domcontentloaded" });
await page.getByText("Ingredients").first().waitFor({ timeout: 60000 });
await page.getByRole("button", { name: "Show nutrition per serving" }).click();
await page.getByText("Nutrition per serving").waitFor({ timeout: 15000 });
await page.waitForTimeout(1000);
await page.screenshot({ path: `${OUT}/03-mobile-nutrition-dialog.png` });
console.log("shot: 03-mobile-nutrition-dialog");

await browser.close();
console.log("done");
