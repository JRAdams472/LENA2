// LEN-240 proof capture: ingredient-aware preferred-item picker in the recipe editor.
//   node tools/wiki-shots/len240-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len240-proof";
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

// Resolve a demo recipe.
const pr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { recipes(page: 1, pageSize: 5) { items { id name } } }` },
});
const recipes = (await pr.json()).data?.recipes?.items ?? [];
if (!recipes.length) throw new Error("no recipes — run seed_demo.py first");
const recipeId = recipes[0].id;
console.log("recipe:", recipeId, recipes[0].name);

await page.goto(`${BASE}/member/recipes/${recipeId}`, { waitUntil: "domcontentloaded" });
await page.getByText("Ingredients").first().waitFor({ timeout: 60000 });
await page.waitForTimeout(1500);

// 1. Select "olive oil" in the ingredient picker.
const ingBox = page.getByLabel("Ingredient").first();
await ingBox.click();
await ingBox.fill("olive oil");
const opt = page.locator(".MuiAutocomplete-popper li", { hasText: "olive oil" }).first();
await opt.waitFor({ timeout: 15000 });
await opt.click();
await page.waitForTimeout(1200);

// 2. Open the brand dropdown with NO typed text — linked items ride the top.
const brandBox = page.getByLabel("Preferred brand (optional)").first();
await brandBox.click();
await page.waitForTimeout(1500);
await page.screenshot({ path: `${OUT}/01-linked-items-no-text.png` });
console.log("shot: 01-linked-items-no-text");

// read back the first few options for the proof log
const optionTexts = await page.locator(".MuiAutocomplete-popper li").allTextContents();
console.log("dropdown options:", JSON.stringify(optionTexts.slice(0, 6)));

// 3. Close, then type "ol" — linked matches first, catalog below.
await page.keyboard.press("Escape");
await brandBox.click();
await brandBox.fill("ol");
await page.waitForTimeout(1800);
await page.screenshot({ path: `${OUT}/02-typed-merge.png` });
console.log("shot: 02-typed-merge");
const typedTexts = await page.locator(".MuiAutocomplete-popper li").allTextContents();
console.log("typed options:", JSON.stringify(typedTexts.slice(0, 8)));

await browser.close();
console.log("done");
