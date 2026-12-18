// LEN-241 proof capture: alias-aware ingredient search in the recipe-editor picker.
//   node tools/wiki-shots/len241-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len241-proof";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";
mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const res = await ctx.get(`${ISSUER}/token?sub=e2e-user-1&email=e2e%40example.com&name=E2E%20User`);
const { id_token } = await res.json();

// GraphQL-level proof first: search the alias string directly.
const gr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { ingredients(page: 1, pageSize: 10, search: "large eggs") { items { id name } } }` },
});
const hits = (await gr.json()).data?.ingredients?.items ?? [];
console.log('graphql search "large eggs" ->', JSON.stringify(hits.map((h) => h.name)));

const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await context.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
const page = await context.newPage();

const pr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { recipes(page: 1, pageSize: 5) { items { id name } } }` },
});
const recipes = (await pr.json()).data?.recipes?.items ?? [];
if (!recipes.length) throw new Error("no recipes — run seed_demo.py first");

await page.goto(`${BASE}/member/recipes/${recipes[0].id}`, { waitUntil: "domcontentloaded" });
await page.getByText("Ingredients").first().waitFor({ timeout: 60000 });
await page.waitForTimeout(1500);

// Type the alias — the canonical ingredient "eggs" must appear.
const ingBox = page.getByLabel("Ingredient").first();
await ingBox.click();
await ingBox.fill("large eggs");
await page.waitForTimeout(1800);
const options = await page.locator(".MuiAutocomplete-popper li").allTextContents();
console.log("picker options for 'large eggs':", JSON.stringify(options.slice(0, 6)));
await page.screenshot({ path: `${OUT}/01-alias-search.png` });
console.log("shot: 01-alias-search");

await browser.close();
console.log("done");
