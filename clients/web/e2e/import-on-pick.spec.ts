import { test, expect } from "@playwright/test";
import { graphql, mintToken } from "./helpers";

// Import-on-pick (LEN-199): unactivated USDA staging rows appear in the
// grocery-list picker badged "new from USDA"; picking one materializes the
// catalog row and adds the line in a single flow. Relies on the demo staging
// seed (migrations/seed/0003_fdc_staging_demo.sql).
//
// The test is state-aware because materialization is one-way: once a demo
// row is materialized it never appears as a staging offer again. With two
// seeded rows, retries exercise the second row; once both are materialized
// the test validates the converged end state instead of the flow.
test.describe("import-on-pick", () => {
  test("USDA staging offer materializes and lands on the list", async ({
    page,
    request,
  }) => {
    test.setTimeout(90_000);
    const token = await mintToken(request);

    const list = await graphql<{ generateGroceryList: { id: string } }>(
      request,
      token,
      `mutation { generateGroceryList { id } }`
    );
    const listId = list.generateGroceryList.id;

    const offers = await graphql<{
      importableItems: { displayName: string }[];
    }>(
      request,
      token,
      `query ($search: String!) { importableItems(search: $search) { displayName } }`,
      { search: "E2E Demo" }
    );

    // The combobox input, not the listbox that inherits its label.
    const input = page.getByRole("combobox", { name: "Ingredient or item" });

    if (offers.importableItems.length === 0) {
      // Both demo rows already materialized (retry-after-success): the
      // converged state must hold — no badges, ordinary catalog options.
      await page.goto(`/member/grocery-lists/${listId}`);
      await input.click();
      await input.fill("E2E Demo");
      await expect(
        page.getByRole("option").filter({ hasText: "new from USDA" })
      ).toHaveCount(0, { timeout: 10_000 });
      await expect(
        page.getByRole("option").filter({ hasText: "E2e Demo" }).first()
      ).toBeVisible();
      return;
    }

    const target = offers.importableItems[0].displayName;
    const distinctive = target.split(",")[0]; // leading segment is distinctive enough for filtering

    await page.goto(`/member/grocery-lists/${listId}`);
    await input.click();
    await input.fill("E2E Demo");

    // The badged staging offer appears after catalog results.
    const offer = page
      .getByRole("option")
      .filter({ hasText: "new from USDA" })
      .filter({ hasText: distinctive })
      .first();
    await expect(offer).toBeVisible({ timeout: 10_000 });
    await offer.click();

    await page
      .locator(".MuiPaper-root", { has: page.getByRole("combobox", { name: "Ingredient or item" }) })
      .getByRole("button", { name: "Add", exact: true })
      .click();

    // The line lands with the composed display name — never the raw FDC caps.
    await expect(
      page.getByTestId(/^grocery-row-/).filter({ hasText: distinctive }).first()
    ).toBeVisible({ timeout: 10_000 });

    // Materialization is idempotent and the row is now a real catalog row:
    // the staging offer no longer appears for the same search.
    await input.click();
    await input.fill("E2E Demo");
    await expect(
      page.getByRole("option").filter({ hasText: "new from USDA" }).filter({ hasText: distinctive })
    ).toHaveCount(0, { timeout: 10_000 });
    // Instead the materialized catalog row is an ordinary option.
    await expect(
      page.getByRole("option").filter({ hasText: distinctive }).first()
    ).toBeVisible();
  });
});
