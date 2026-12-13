// LEN-199 proof capture: import-on-pick + include-legacy against lena2shots.
//   node tools/wiki-shots/len199-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len199-proof";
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

// Resolve the demo grocery list.
const lr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { groceryLists(page: 1, pageSize: 5) { items { id name } } }` },
});
const lists = (await lr.json()).data?.groceryLists?.items ?? [];
if (!lists.length) throw new Error("no grocery lists — run seed_demo.py first");
const listId = lists[0].id;
console.log("grocery list:", listId, lists[0].name);

await page.goto(`${BASE}/member/grocery-lists/${listId}`, { waitUntil: "domcontentloaded" });
await page.getByText("Jot something down").waitFor({ timeout: 60000 });
await page.waitForTimeout(1000);

// Type the demo search — USDA staging offers appear with the badge.
const input = page.getByLabel("Ingredient or item");
await input.click();
await input.fill("e2e demo");
const usdaOption = page.getByText("new from USDA").first();
await usdaOption.waitFor({ timeout: 30000 });
await page.waitForTimeout(600);
await page.screenshot({ path: `${OUT}/01-picker-usda-offers.png` });
console.log("shot: 01-picker-usda-offers");

// Pick the granola offer and add it.
await page.getByRole("option", { name: /granola/i }).click();
await page.waitForTimeout(400);
const addForm = page.locator(".MuiPaper-root", { has: page.getByLabel("Ingredient or item") });
await addForm.getByRole("button", { name: "Add", exact: true }).click();
await page.getByText(/granola/i).first().waitFor({ timeout: 30000 });
await page.waitForTimeout(1200);
await page.screenshot({ path: `${OUT}/02-materialized-on-list.png` });
console.log("shot: 02-materialized-on-list");

// Items browse page — include-legacy toggle.
await page.goto(`${BASE}/member/inventory/items`, { waitUntil: "domcontentloaded" });
await page.waitForTimeout(2500);
await page.screenshot({ path: `${OUT}/03-items-browse.png` });
console.log("shot: 03-items-browse");

await browser.close();
console.log("done");
