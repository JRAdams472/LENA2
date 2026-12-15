// LEN-225 proof capture: per-meal + per-day nutrition popups on the meal planner.
//   node tools/wiki-shots/len225-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len225-proof";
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

// Resolve the demo meal plan.
const pr = await ctx.post(`${BASE}/graphql`, {
  headers: { Authorization: `Bearer ${id_token}` },
  data: { query: `query { mealPlans(page: 1, pageSize: 5) { items { id name } } }` },
});
const plans = (await pr.json()).data?.mealPlans?.items ?? [];
if (!plans.length) throw new Error("no meal plans — run seed_demo.py first");
const planId = plans[0].id;
console.log("meal plan:", planId, plans[0].name);

await page.goto(`${BASE}/member/meal-plans/${planId}`, { waitUntil: "domcontentloaded" });
await page.getByText("Weekly Grid").waitFor({ timeout: 60000 });
await page.waitForTimeout(1500);

// 1. The grid with flame buttons, no bare nutrient text in cells.
await page.screenshot({ path: `${OUT}/01-planner-grid.png` });
console.log("shot: 01-planner-grid");

// 2. Per-meal popup: open the first filled slot's nutrition.
const mealBtn = page.getByRole("button", { name: /^Nutrition for / }).first();
await mealBtn.waitFor({ timeout: 10000 });
const mealLabel = await mealBtn.getAttribute("aria-label");
console.log("opening meal popup:", mealLabel);
await mealBtn.click();
await page.getByText("Meal nutrition").waitFor({ timeout: 15000 });
await page.waitForTimeout(800);
await page.screenshot({ path: `${OUT}/02-meal-nutrition-popup.png` });
console.log("shot: 02-meal-nutrition-popup");
await page.getByRole("button", { name: "Close", exact: true }).click();
await page.waitForTimeout(500);

// 3. Per-day popup from a day header.
const dayBtn = page.getByRole("button", { name: /^Mon nutrition$/ }).first();
await dayBtn.click();
await page.getByText("Day nutrition").waitFor({ timeout: 15000 });
await page.waitForTimeout(800);
await page.screenshot({ path: `${OUT}/03-day-nutrition-popup.png` });
console.log("shot: 03-day-nutrition-popup");
await page.getByRole("button", { name: "Close", exact: true }).click();
await page.waitForTimeout(500);

// 4. Mobile viewport — narrow layout with day flames.
const mctx = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2 });
await mctx.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), id_token);
const mpage = await mctx.newPage();
await mpage.goto(`${BASE}/member/meal-plans/${planId}`, { waitUntil: "domcontentloaded" });
await mpage.getByText("Weekly Grid").waitFor({ timeout: 60000 });
await mpage.waitForTimeout(1500);
await mpage.screenshot({ path: `${OUT}/04-planner-mobile.png` });
console.log("shot: 04-planner-mobile");

// 5. Mobile meal popup (full-screen dialog).
const mMealBtn = mpage.getByRole("button", { name: /^Nutrition for / }).first();
await mMealBtn.click();
await mpage.getByText("Meal nutrition").waitFor({ timeout: 15000 });
await mpage.waitForTimeout(800);
await mpage.screenshot({ path: `${OUT}/05-meal-popup-mobile.png` });
console.log("shot: 05-meal-popup-mobile");

await browser.close();
console.log("done");
