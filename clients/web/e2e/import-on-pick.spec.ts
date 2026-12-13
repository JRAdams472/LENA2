import { test, expect } from "@playwright/test";
import { graphql, mintToken } from "./helpers";

// Import-on-pick (LEN-199): unactivated USDA staging rows appear in the
// grocery-list picker badged "new from USDA"; picking one materializes the
// catalog row and adds the line in a single flow. Relies on the demo staging
// seed (migrations/seed/0003_fdc_staging_demo.sql).
test.describe("import-on-pick", () => {
  test("USDA staging offer materializes and lands on the list", async ({
    page,
    request,
  }) => {
    test.setTimeout(90_000);
    const token = await mintToken(request);

    // A grocery list to add into — generated without a meal plan.
    const list = await graphql<{ generateGroceryList: { id: string } }>(
      request,
      token,
      `mutation { generateGroceryList { id } }`
    );
    const listId = list.generateGroceryList.id;

    // The staging rows must be searchable before touching the UI — guards
    // against a missing demo seed failing the test in a confusing place.
    const offers = await graphql<{
      importableItems: { displayName: string }[];
    }>(
      request,
      token,
      `query ($search: String!) { importableItems(search: $search) { displayName } }`,
      { search: "E2E Demo Crunchy" }
    );
    expect(
      offers.importableItems.some((o) => o.displayName.includes("Crunchy Granola")),
      "demo staging seed offers the granola row"
    ).toBeTruthy();

    await page.goto(`/member/grocery-lists/${listId}`);

    const input = page.getByLabel("Ingredient or item");
    await input.click();
    await input.fill("E2E Demo Crunchy");

    // The badged staging offer appears after catalog results.
    const offer = page.getByRole("option").filter({ hasText: "new from USDA" }).first();
    await expect(offer).toBeVisible({ timeout: 10_000 });
    await expect(offer).toContainText("E2e Demo Crunchy Granola Clusters");
    await offer.click();

    await page.getByRole("button", { name: "Add", exact: true }).click();

    // The line lands with the composed display name — never the raw FDC caps.
    await expect(
      page.getByTestId(/^grocery-row-/).filter({ hasText: "Crunchy Granola Clusters" }).first()
    ).toBeVisible({ timeout: 10_000 });

    // Materialization is idempotent and the row is now a real catalog row:
    // the staging offer no longer appears for the same search.
    await input.click();
    await input.fill("E2E Demo Crunchy");
    await expect(
      page.getByRole("option").filter({ hasText: "new from USDA" })
    ).toHaveCount(0, { timeout: 10_000 });
    // Instead the materialized catalog row is an ordinary option.
    await expect(
      page.getByRole("option").filter({ hasText: "Crunchy Granola Clusters" }).first()
    ).toBeVisible();
  });
});
