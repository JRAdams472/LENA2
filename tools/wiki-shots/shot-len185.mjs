// Capture LEN-185 feature-gate proof screenshots against the lena2shots e2e stack.
//
//   node tools/wiki-shots/shot-len185.mjs
//
// Expects the isolated stack to be running. Set SHOTS_MODE=enabled after
// recreating api with the feature flags on to capture the comparison shot.
//
// Env: SHOTS_OUT (default ./wiki-shots/len185), SHOTS_BASE, SHOTS_ISSUER,
//      SHOTS_MODE (disabled|enabled, default disabled).

import { createRequire } from "node:module";
import { mkdirSync } from "node:fs";

const require = createRequire(new URL("../../clients/web/package.json", import.meta.url));
const { chromium, request } = require("playwright");

const MODE = process.env.SHOTS_MODE ?? "disabled";
const OUT = process.env.SHOTS_OUT ?? "wiki-shots/len185";
const BASE = process.env.SHOTS_BASE ?? "http://localhost";
const ISSUER = process.env.SHOTS_ISSUER ?? "http://localhost:8085";

mkdirSync(OUT, { recursive: true });

const ctx = await request.newContext();
const tokenResponse = await ctx.get(
  `${ISSUER}/token?sub=e2e-user-1&email=${encodeURIComponent("e2e@example.com")}&name=${encodeURIComponent("E2E User")}`
);
const idToken = (await tokenResponse.json()).id_token;

const browser = await chromium.launch();
const context = await browser.newContext({
  viewport: { width: 1440, height: 900 },
  deviceScaleFactor: 2,
});
await context.addInitScript(
  (token) => window.localStorage.setItem("lena_id_token", token),
  idToken
);
const page = await context.newPage();

await page.goto(`${BASE}/member/recipes`, { waitUntil: "domcontentloaded" });
await page.getByText("Recipes", { exact: true }).first().waitFor({ timeout: 60000 });
await page.getByText("Garlic Butter Pasta", { exact: false }).first().waitFor({ timeout: 60000 });
await page.waitForTimeout(1200);

const uploadButton = page.getByRole("button", { name: "Upload Recipe Scan" });
const visible = await uploadButton.isVisible().catch(() => false);
if (MODE === "disabled" && visible) {
  throw new Error("Upload Recipe Scan is visible even though the feature gate is disabled");
}
if (MODE === "enabled" && !visible) {
  throw new Error("Upload Recipe Scan is not visible even though the feature gate is enabled");
}

await page.screenshot({ path: `${OUT}/len185-recipes-scan-${MODE}.png`, fullPage: false });
console.log(`shot: len185-recipes-scan-${MODE} (button visible: ${visible})`);

await browser.close();
