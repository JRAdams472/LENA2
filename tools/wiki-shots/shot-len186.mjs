// Capture LEN-186 login-provider proof against a web container built with
// Google + Apple public client IDs and the other provider IDs empty.
//
//   SHOTS_BASE=http://localhost:3100 node tools/wiki-shots/shot-len186.mjs
//
// Env: SHOTS_OUT (default ./wiki-shots/len186), SHOTS_BASE (default
// http://localhost:3100).

import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium } = require("playwright");

const OUT = process.env.SHOTS_OUT ?? "wiki-shots/len186";
const BASE = process.env.SHOTS_BASE ?? "http://localhost:3100";

mkdirSync(OUT, { recursive: true });

const browser = await chromium.launch();
const context = await browser.newContext({
  viewport: { width: 1440, height: 900 },
  deviceScaleFactor: 2,
});
const page = await context.newPage();

await page.goto(`${BASE}/login`, { waitUntil: "domcontentloaded" });
await page.getByRole("button", { name: "Continue with Apple" }).waitFor({ timeout: 30000 });
await page.waitForTimeout(1500);

for (const label of ["Continue with Discord", "Continue with Microsoft", "Continue with Facebook"]) {
  const count = await page.getByRole("button", { name: label }).count();
  if (count !== 0) throw new Error(`${label} rendered despite an empty public client id`);
}

await page.screenshot({ path: `${OUT}/len186-login-google-apple-only.png`, fullPage: false });
console.log("shot: len186-login-google-apple-only");
console.log("visible provider evidence: Apple present; Discord/Microsoft/Facebook absent");

await browser.close();
