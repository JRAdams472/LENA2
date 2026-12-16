// LEN-221 proof capture: per-item nutrition popup on the items page.
//   node tools/wiki-shots/len221-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len221-proof";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";
mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const res = await ctx.get(`${ISSUER}/token?sub=e2e-user-1&email=e2e%40example.com&name=E2E%20User`);
const { id_token } = await res.json();

const gqlPost = async (query, variables = {}) => {
  const r = await ctx.post(`${BASE}/graphql`, {
    headers: { Authorization: `Bearer ${id_token}` },
    data: { query, variables },
  });
  return (await r.json()).data;
};

// Find a catalog item with rich nutrition via the itemNutrition query itself:
// scan the first page of items and keep the one with the most entries.
const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await context.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
const page = await context.newPage();

const list = await gqlPost(`query { items(page: 1, pageSize: 50) { items { id name nutrients { amount } } } }`);
const rows = list?.items?.items ?? [];
if (!rows.length) throw new Error("no items — run seed_demo.py first");
let best = null;
for (const row of rows) {
  const d = await gqlPost(`query ($id: ID!) { itemNutrition(itemId: $id) { entries { name } sourceIngredient } }`, { id: row.id });
  const count = d?.itemNutrition?.entries?.length ?? 0;
  if (!best || count > best.count) best = { ...row, count, sourceIngredient: d.itemNutrition.sourceIngredient };
}
console.log("richest item:", best.name, "entries:", best.count, "sourceIngredient:", best.sourceIngredient);

await page.goto(`${BASE}/member/inventory/items`, { waitUntil: "domcontentloaded" });
await page.getByRole("button", { name: /create/i }).waitFor({ timeout: 60000 });
await page.waitForTimeout(1200);

// 1. Items browse with the flame affordances in the actions column.
await page.screenshot({ path: `${OUT}/01-items-browse.png` });
console.log("shot: 01-items-browse");

// 2. Open the nutrition popup on the richest row visible on the page.
//    If the richest item is not on the first page, fall back to the first flame.
// Prefer a canonical rich label for the hero proof shot — the first-page
// maximum can be a sparse all-zero row.
const preferred = ["Ahold Cheese Blue", best.name];
let flame = null;
for (const name of preferred) {
  const candidate = page.getByRole("button", { name: `Nutrition for ${name}` }).first();
  if ((await candidate.count()) > 0) { flame = candidate; console.log("popup target:", name); break; }
}
if (!flame) {
  console.log("no preferred item visible — using first visible flame");
  flame = page.getByRole("button", { name: /^Nutrition for / }).first();
}
await flame.click();
await page.getByText("Nutrition per 100 g").waitFor({ timeout: 15000 });
await page.waitForTimeout(800);
await page.screenshot({ path: `${OUT}/02-item-nutrition-popup.png` });
console.log("shot: 02-item-nutrition-popup");
await page.getByRole("button", { name: "Close", exact: true }).click();
await page.waitForTimeout(500);

// 3. Empty state: find an item with zero nutrient rows.
let bare = null;
for (const row of rows) {
  const d = await gqlPost(`query ($id: ID!) { itemNutrition(itemId: $id) { entries { name } } }`, { id: row.id });
  if ((d?.itemNutrition?.entries?.length ?? 0) === 0) { bare = row; break; }
}
if (bare) {
  console.log("bare item:", bare.name);
  const bareFlame = page.getByRole("button", { name: `Nutrition for ${bare.name}` }).first();
  if ((await bareFlame.count()) > 0) {
    await bareFlame.click();
    await page.getByText("No nutrition data yet").waitFor({ timeout: 15000 });
    await page.waitForTimeout(600);
    await page.screenshot({ path: `${OUT}/03-item-nutrition-empty.png` });
    console.log("shot: 03-item-nutrition-empty");
    await page.getByRole("button", { name: "Close", exact: true }).click();
  } else {
    console.log("bare item not visible on first page — skipping empty-state shot");
  }
} else {
  console.log("no bare item found — skipping empty-state shot");
}

// 4. Mobile viewport popup.
const mctx = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2 });
await mctx.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
const mpage = await mctx.newPage();
await mpage.goto(`${BASE}/member/inventory/items`, { waitUntil: "domcontentloaded" });
await mpage.waitForTimeout(2500);
let mflame = mpage.getByRole("button", { name: "Nutrition for Ahold Cheese Blue" }).first();
if ((await mflame.count()) === 0) {
  mflame = mpage.getByRole("button", { name: /^Nutrition for / }).first();
}
await mflame.waitFor({ timeout: 15000 });
await mflame.click();
await mpage.getByText("Nutrition per 100 g").waitFor({ timeout: 15000 });
await mpage.waitForTimeout(800);
await mpage.screenshot({ path: `${OUT}/04-item-popup-mobile.png` });
console.log("shot: 04-item-popup-mobile");

await browser.close();
console.log("done");
