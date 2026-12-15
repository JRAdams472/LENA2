import { test, expect } from "@playwright/test";
import { graphql, mintToken, unique } from "./helpers";

test.describe("meal plan detail", () => {
  test("view the weekly grid and manage a slot", async ({
    page,
    request,
  }) => {
    const token = await mintToken(request);
    const planName = unique("E2E PlanDetail");

    const created = await graphql<{ createMealPlan: { id: string } }>(
      request,
      token,
      `mutation ($input: CreateMealPlanInput!) {
        createMealPlan(input: $input) { id }
      }`,
      {
        input: {
          name: planName,
          weekStartDate: "2026-09-07",
          weekStartDayOfWeek: 1,
        },
      }
    );
    const planId = created.createMealPlan.id;

    try {
      await page.goto(`/member/meal-plans/${planId}`);

      // Header and weekly grid.
      await expect(
        page.getByRole("heading", { name: planName })
      ).toBeVisible();
      await expect(
        page.getByText(/Week starting/).first()
      ).toContainText(new Date(2026, 8, 7).toLocaleDateString());
      await expect(
        page.getByRole("heading", { name: "Weekly Grid" })
      ).toBeVisible();
      await expect(
        page.getByRole("button", { name: "Create Grocery List" })
      ).toBeVisible();

      // Empty cells show a soft empty label; open the first one
      // (Sun - Breakfast). The slot editor is a MUI Dialog.
      await page.getByText(/Nothing planned/).first().click();
      await expect(page.getByText("Sun - Breakfast")).toBeVisible();

      // Save a slot with a replacement note.
      const note = unique("E2E note");
      await page.getByLabel("Replacement Note").fill(note);
      await page.getByRole("button", { name: "Save" }).click();
      await expect(page.getByText("Sun - Breakfast")).toHaveCount(0);
      await expect(page.getByText(note)).toBeVisible();

      // Reopen the same cell via its edit affordance — the slot body is
      // no longer the editor trigger — and remove the slot. Destructive
      // asks for confirmation first.
      await page.getByRole("button", { name: "Edit Sun Breakfast" }).click();
      await expect(page.getByText("Sun - Breakfast")).toBeVisible();
      await page
        .getByRole("button", { name: "Remove Slot" })
        .click();
      await page
        .getByRole("dialog")
        .getByRole("button", { name: "Remove" })
        .click();
      await expect(page.getByText(note)).toHaveCount(0);
    } finally {
      await graphql(
        request,
        token,
        `mutation ($id: ID!) { deleteMealPlan(id: $id) }`,
        { id: planId }
      ).catch(() => undefined);
    }
  });
});
