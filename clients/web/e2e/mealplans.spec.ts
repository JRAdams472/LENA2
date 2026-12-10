import { test, expect } from "@playwright/test";
import { graphql, mintToken, unique } from "./helpers";

test.describe("meal plans", () => {
  test("create a plan, open it, generate a grocery list", async ({
    page,
    request,
  }) => {
    const token = await mintToken(request);
    const planName = unique("E2E Plan");

    await page.goto("/member/meal-plans");
    await page
      .getByRole("button", { name: "Create", exact: true })
      .click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Plan Name").fill(planName);
    await dialog.getByLabel("Week Start Date").fill("2026-09-07");
    await dialog.getByRole("button", { name: "Save" }).click();

    const row = page.getByRole("row", { name: new RegExp(planName) });
    await expect(row).toBeVisible();

    // Manage navigates to the detail page.
    await row.getByRole("link", { name: "Manage" }).click();
    await expect(page).toHaveURL(/\/meal-plans\/(\d+)/);
    const planId = page.url().match(/\/meal-plans\/(\d+)/)![1];

    try {
      // Generate a grocery list for the plan via the grocery-lists page.
      await page.goto("/member/grocery-lists");
      await page
        .getByRole("button", { name: "Create", exact: true })
        .click();
      const genDialog = page.getByRole("dialog");
      await genDialog.getByLabel("Meal plan").click();
      await page.getByRole("option", { name: planName }).click();
      await genDialog.getByRole("button", { name: "Generate" }).click();

      // Success navigates to the new list's detail page.
      await expect(page).toHaveURL(/\/grocery-lists\/\d+/);
      await expect(
        page.getByRole("heading", { name: "Grocery List" })
      ).toBeVisible();

      // Add a manual item, check it off, then remove it. The "Add" button
      // must be scoped to the manual-item box — restock suggestion rows have
      // their own Add buttons.
      const manualBox = page
        .locator("div")
        .filter({ has: page.getByLabel("Ingredient or item") })
        .filter({ has: page.getByRole("button", { name: "Add" }) })
        .last();
      await page.getByLabel("Ingredient or item").fill("E2E Eggs");
      await page.getByLabel("Qty").fill("2");
      await page.getByLabel("Unit").fill("ea");
      await manualBox.getByRole("button", { name: "Add" }).click();
      await expect(page.getByText("E2E Eggs")).toBeVisible();

      const itemRow = page
        .locator("div")
        .filter({ has: page.getByRole("checkbox") })
        .filter({ hasText: "E2E Eggs" })
        .last();
      await itemRow.getByRole("checkbox").click();
      await expect(itemRow.getByRole("checkbox")).toBeChecked();

      await itemRow.getByRole("button", { name: "delete item" }).click();
      // Delete is instant + undo snackbar, so the row detaches but the
      // snackbar still mentions the name — assert on the row itself.
      await expect(itemRow).toHaveCount(0);
    } finally {
      // Attempt cleanup but tolerate the FK violation if a generated
      // grocery list still references the plan (deleteGroceryList exists
      // but the generated list id isn't captured in this test).
      await graphql(
        request,
        token,
        `mutation ($id: ID!) { deleteMealPlan(id: $id) }`,
        { id: planId }
      ).catch(() => undefined);
    }
  });

  test("create a manual grocery list without a meal plan", async ({
    page,
  }) => {
    await page.goto("/member/grocery-lists");
    await page
      .getByRole("button", { name: "Create", exact: true })
      .click();
    const dialog = page.getByRole("dialog");
    // The manual option is the default selection.
    await expect(
      dialog.getByLabel("Meal plan")
    ).toContainText("Manual list (no meal plan)");
    await dialog.getByRole("button", { name: "Generate" }).click();

    // Success navigates to the new (empty) list's detail page.
    await expect(page).toHaveURL(/\/grocery-lists\/\d+/);
    await expect(
      page.getByRole("heading", { name: "Grocery List" })
    ).toBeVisible();

    // The lists page labels it "Manual list".
    await page.goto("/member/grocery-lists");
    await expect(page.getByText("Manual list").first()).toBeVisible();
  });

  test("edit and delete a meal plan", async ({ page }) => {
    const planName = unique("E2E PlanEdit");

    await page.goto("/member/meal-plans");
    await page
      .getByRole("button", { name: "Create", exact: true })
      .click();
    let dialog = page.getByRole("dialog");
    await dialog.getByLabel("Plan Name").fill(planName);
    await dialog.getByLabel("Week Start Date").fill("2026-09-14");
    await dialog.getByRole("button", { name: "Save" }).click();

    const row = page.getByRole("row", { name: new RegExp(planName) });
    await expect(row).toBeVisible();

    await row.getByRole("button", { name: "Details" }).click();
    dialog = page.getByRole("dialog");
    const renamed = `${planName} v2`;
    await dialog.getByLabel("Plan Name").fill(renamed);
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(page.getByText(renamed)).toBeVisible();

    const row2 = page.getByRole("row", { name: new RegExp(renamed) });
    await row2.getByTestId("row-delete-button").click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "Delete" })
      .click();
    await expect(page.getByText(renamed)).toHaveCount(0);
  });
});
