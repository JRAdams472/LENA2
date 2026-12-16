// LEN-226 proof capture: Food Nutrients page removal + Nutrient Types admin guard.
//   node tools/wiki-shots/len226-proof.mjs
import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len226-proof";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";
mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const token = async (sub, email, name) => {
  const res = await ctx.get(`${ISSUER}/token?sub=${sub}&email=${encodeURIComponent(email)}&name=${encodeURIComponent(name)}`);
  return (await res.json()).id_token;
};
const adminToken = await token("e2e-user-1", "e2e@example.com", "E2E User");
const memberToken = await token("e2e-user-3", "e2e-member@example.com", "E2E Member");

const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await context.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), adminToken);
const page = await context.newPage();

// 1. Nutrient Types still loads for admins — reference data stays.
await page.goto(`${BASE}/member/inventory/nutrient-types`, { waitUntil: "domcontentloaded" });
await page.getByText("Nutrient Types").first().waitFor({ timeout: 60000 });
await page.waitForTimeout(1500);
await page.screenshot({ path: `${OUT}/01-nutrient-types-admin.png` });
console.log("shot: 01-nutrient-types-admin");

// 2. The inventory nav no longer lists Food Nutrients — open the admin nav section.
await page.goto(`${BASE}/member/inventory/items`, { waitUntil: "domcontentloaded" });
await page.getByRole("button", { name: /create/i }).waitFor({ timeout: 60000 });
await page.waitForTimeout(1200);
await page.screenshot({ path: `${OUT}/02-inventory-nav.png` });
console.log("shot: 02-inventory-nav");

// 3. Direct navigation to the deleted route 404s.
await page.goto(`${BASE}/member/inventory/food-nutrients`, { waitUntil: "domcontentloaded" });
await page.waitForTimeout(2500);
await page.screenshot({ path: `${OUT}/03-food-nutrients-404.png` });
console.log("shot: 03-food-nutrients-404");

// 4. Non-admin direct navigation to Nutrient Types is rejected.
const memberCtx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });
await memberCtx.addInitScript((t) => window.localStorage.setItem("lena_id_token", t), memberToken);
const mpage = await memberCtx.newPage();
await mpage.goto(`${BASE}/member/inventory/nutrient-types`, { waitUntil: "domcontentloaded" });
await mpage.getByText("Forbidden: this page requires the admin role.").waitFor({ timeout: 60000 });
await mpage.waitForTimeout(1000);
await mpage.screenshot({ path: `${OUT}/04-nutrient-types-forbidden.png` });
console.log("shot: 04-nutrient-types-forbidden");

await browser.close();
console.log("done");
