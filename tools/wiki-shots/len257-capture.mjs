// Capture LEN-252 household-recipe screens against the lena2shots stack.
// Run after seed_demo.py + len257_seed.py:
//   node tools/wiki-shots/len257-capture.mjs
//
// Shoots the recipes list (Private/Pending/Rejected badges), a member's
// private recipe detail with the submit action, the pending-locked detail,
// the rejected detail with the admin's reason, and the admin pending-review
// queue with the member-submissions section.

import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "len257-shots";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";

mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();

async function token(sub, email, name) {
  const res = await ctx.get(
    `${ISSUER}/token?sub=${sub}&email=${encodeURIComponent(email)}&name=${encodeURIComponent(name)}`
  );
  return (await res.json()).id_token;
}

const adminToken = await token("e2e-user-1", "e2e@example.com", "E2E User");
const memberToken = await token("e2e-user-3", "e2e-member@example.com", "E2E Member");

async function recipeId(tok, name) {
  const r = await ctx.post(`${BASE}/graphql`, {
    headers: { Authorization: `Bearer ${tok}` },
    data: {
      query: `query ($s: String) { recipes(page: 1, pageSize: 10, search: $s) { items { id name } } }`,
      variables: { s: name },
    },
  });
  const body = await r.json();
  const hit = body.data?.recipes?.items?.find((i) => i.name === name);
  if (!hit) throw new Error(`recipe not found: ${name}`);
  return hit.id;
}

const browser = await chromium.launch();

async function session(tok) {
  const context = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
  });
  await context.addInitScript(
    (t) => window.localStorage.setItem("lena_id_token", t),
    tok
  );
  return context.newPage();
}

async function shot(page, name, path, waitFor) {
  await page.goto(`${BASE}${path}`, { waitUntil: "domcontentloaded" });
  if (waitFor) {
    try {
      await page.getByText(waitFor, { exact: false }).first().waitFor({ timeout: 60000 });
    } catch (e) {
      console.log("shot failed:", name, "url:", page.url());
      console.log((await page.locator("body").innerText()).slice(0, 800));
      throw e;
    }
  }
  await page.waitForTimeout(1200);
  await page.screenshot({ path: `${OUT}/${name}.png`, fullPage: false });
  console.log("shot:", name);
}

const stirfryId = await recipeId(memberToken, "Member's Weeknight Stir-Fry");
const dumplingId = await recipeId(memberToken, "Grandma's Dumpling Soup");
const nachosId = await recipeId(memberToken, "Quick Microwave Nachos");

// Member session — the household-recipe states.
const member = await session(memberToken);
await shot(member, "recipes", "/recipes", "Herb Roast Chicken");
await shot(member, "recipe-detail-private", `/recipes/${stirfryId}`, "Submit");
await shot(member, "recipe-detail-pending", `/recipes/${dumplingId}`, "Awaiting");
await shot(member, "recipe-detail-rejected", `/recipes/${nachosId}`, "returned");

// Admin session — the review queue with member submissions.
const admin = await session(adminToken);
await shot(admin, "recipes-pending", "/member/recipes/pending", "Dumpling");

await browser.close();
console.log("len257 capture done");
