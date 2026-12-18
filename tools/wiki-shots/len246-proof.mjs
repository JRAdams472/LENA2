// LEN-246 proof capture: the partial-nutrition warning names the exact
// unmeasurable lines with quantities and corrective actions. Uses the
// seeded Garlic Butter Pasta — its "3 each garlic" / "1 tsp salt" lines
// have no weight bridge in the shots seed.
//   node tools/wiki-shots/len246-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len246-proof";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";
mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const res = await ctx.get(`${ISSUER}/token?sub=e2e-user-1&email=e2e%40example.com&name=E2E%20User`);
const { id_token } = await res.json();

// Confirm the backend detail end-to-end before touching the browser.
const pr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: {
    query: `query { recipes(page: 1, pageSize: 50, search: "garlic") { items { id name } } }`,
  },
});
const recipes = (await pr.json()).data?.recipes?.items ?? [];
const pasta = recipes.find((r) => r.name.toLowerCase().includes("garlic"));
if (!pasta) throw new Error("garlic butter pasta not seeded — run seed_demo.py first");

const nr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: {
    query: `query($id: ID!) { recipeNutrition(recipeId: $id) { completeness { unknownMassLineCount unmeasurableLines { name quantity unit reason } } } }`,
    variables: { id: pasta.id },
  },
});
const comp = (await nr.json()).data?.recipeNutrition?.completeness;
console.log("unmeasurableLines from backend:", JSON.stringify(comp?.unmeasurableLines, null, 2));
if (!comp?.unmeasurableLines?.length) throw new Error("backend reports no unmeasurable lines for the seeded recipe");

const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await context.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
await context.addInitScript((t) => window.sessionStorage.setItem("lena_id_token", t), id_token);
const page = await context.newPage();

// Recipes list → open the card dialog, which renders the nutrition panel.
await page.goto(`${BASE}/member/recipes`, { waitUntil: "domcontentloaded" });
await page.getByText("Garlic Butter Pasta").first().waitFor({ timeout: 60000 });
await page.waitForTimeout(1000);
await page.getByText("Garlic Butter Pasta").first().click();

// The partial indicator lists the named lines.
const alert = page.locator('[data-testid="recipe-card-nutrition-partial"]');
await alert.waitFor({ timeout: 30000 });
const list = page.locator('[data-testid="recipe-card-nutrition-unmeasurable"]');
await list.waitFor({ timeout: 10000 });
console.log("unmeasurable list text:", (await list.textContent())?.slice(0, 300));
await page.waitForTimeout(600);
await page.screenshot({ path: `${OUT}/01-unmeasurable-lines-named.png` });
console.log("shot: 01-unmeasurable-lines-named");

await browser.close();
console.log("done");
