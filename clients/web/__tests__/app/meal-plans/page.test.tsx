import "@testing-library/jest-dom";
import { Suspense } from "react";
import userEvent from "@testing-library/user-event";
import { act, render, screen, fireEvent, waitFor , within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import MealPlansPage from "@/app/member/meal-plans/page";
import MealPlanDetailPage from "@/app/member/meal-plans/[id]/page";

const mockFetch = global.fetch as jest.Mock;
const mockPush = jest.fn();

jest.mock("next/navigation", () => ({
  useRouter: jest.fn(() => ({ push: mockPush })),
  useParams: jest.fn(() => ({ id: "1" })),
  usePathname: jest.fn(() => "/member/meal-plans"),
}));

function gql(data: object) {
  return {
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ data }),
  };
}

function getBodies() {
  return mockFetch.mock.calls.map((c) =>
    JSON.parse((c[1] as RequestInit).body as string)
  );
}

function renderPage(element: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>
  );
}

// The detail page resolves `params` via React's `use()`, which suspends —
// the render must be awaited inside act() with a Suspense boundary.
async function renderDetailPage(element: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  let result: ReturnType<typeof render> | undefined;
  await act(async () => {
    result = render(
      <QueryClientProvider client={queryClient}>
        <Suspense fallback={null}>{element}</Suspense>
      </QueryClientProvider>
    );
  });
  return result!;
}

const plan = {
  id: "1",
  name: "Plan 1",
  weekStartDate: "2024-01-01T00:00:00Z",
  isActive: true,
  slots: [],
};

beforeEach(() => {
  mockFetch.mockReset();
  mockPush.mockReset();
  jest.spyOn(window, "confirm").mockReturnValue(true);
});

afterEach(() => {
  jest.restoreAllMocks();
});

describe("meal plans page", () => {
  beforeEach(() => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("createMealPlan")) {
        return Promise.resolve(gql({ createMealPlan: { ...plan, id: "2", name: "Plan 2" } }));
      }
      if (body.query.includes("updateMealPlan")) {
        return Promise.resolve(gql({ updateMealPlan: { ...plan, name: "Plan 1 Updated" } }));
      }
      if (body.query.includes("deleteMealPlan")) {
        return Promise.resolve(gql({ deleteMealPlan: true }));
      }
      if (body.query.includes("mealPlan(")) {
        return Promise.resolve(gql({ mealPlan: plan }));
      }
      return Promise.resolve(
        gql({
          mealPlans: {
            items: [plan],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        })
      );
    });
  });

  it("lists meal plans", async () => {
    renderPage(<MealPlansPage />);
    await waitFor(() => expect(screen.getByText("Plan 1")).toBeInTheDocument());
    expect(
      screen.getByText(new Date(2024, 0, 1).toLocaleDateString())
    ).toBeInTheDocument();
  });

  it("creates a meal plan", async () => {
    renderPage(<MealPlansPage />);
    await waitFor(() => screen.getByText("Plan 1"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    fireEvent.change(screen.getByLabelText("Plan Name"), { target: { value: "Plan 2" } });
    fireEvent.change(screen.getByLabelText("Week Start Date"), { target: { value: "2024-01-08" } });
    fireEvent.mouseDown(screen.getByLabelText("Week Starts On"));
    fireEvent.click(await screen.findByRole("option", { name: "Monday" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const body = getBodies().find((b) => b.query.includes("createMealPlan"));
      expect(body).toBeTruthy();
      expect(body!.variables.input.weekStartDayOfWeek).toBe(1);
    });
  });

  it("offers weekday names instead of a raw day integer", async () => {
    renderPage(<MealPlansPage />);
    await waitFor(() => screen.getByText("Plan 1"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    fireEvent.mouseDown(screen.getByLabelText("Week Starts On"));
    const options = await screen.findAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      "Sunday",
      "Monday",
      "Tuesday",
      "Wednesday",
      "Thursday",
      "Friday",
      "Saturday",
    ]);
  });

  it("edits a meal plan", async () => {
    renderPage(<MealPlansPage />);
    await waitFor(() => screen.getByText("Plan 1"));
    const row = screen.getByText("Plan 1").closest("tr")!;
    fireEvent.click(within(row).getByRole("button", { name: "Details" }));
    fireEvent.change(await screen.findByLabelText("Plan Name"), { target: { value: "Plan 1 Updated" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("updateMealPlan") && b.variables.id === "1")).toBe(true);
    });
  });

  it("keeps the dialog open and shows the error when save fails", async () => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("createMealPlan")) {
        return Promise.resolve({
          ok: true,
          status: 200,
          headers: { get: () => "application/json" },
          json: async () => ({ errors: [{ message: "Duplicate plan name" }] }),
        });
      }
      return Promise.resolve(
        gql({
          mealPlans: {
            items: [plan],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        })
      );
    });
    renderPage(<MealPlansPage />);
    await waitFor(() => screen.getByText("Plan 1"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(screen.getByText("Duplicate plan name")).toBeInTheDocument();
    });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("deletes a meal plan", async () => {
    renderPage(<MealPlansPage />);
    await waitFor(() => screen.getByText("Plan 1"));
    const row = screen.getByText("Plan 1").closest("tr")!;
    fireEvent.click(row.querySelector('[data-testid="row-delete-button"]')!);
    fireEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete" })
    );
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("deleteMealPlan") && b.variables.id === "1")).toBe(true);
    });
  });
});

describe("meal plan detail page", () => {
  const item = {
    id: "1",
    name: "Milk",
    upc12: null,
    upc14: null,
    unit: "gallon",
    brand: { id: "2", name: "DairyCo" },
    category: { id: "3", name: "Dairy", description: null },
    nutrients: [],
    flavors: [],
  };

  const userItem = {
    id: "10",
    currentQty: 5,
    minQty: null,
    purchaseAt: null,
    expiresAt: null,
    notes: null,
    isFavorite: false,
    item: { id: "1" },
  };

  beforeEach(() => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("generateGroceryList")) {
        return Promise.resolve(
          gql({ generateGroceryList: { id: "2", generatedAt: "2024-01-02T00:00:00Z", items: [] } })
        );
      }
      if (body.query.includes("mealPlan(")) {
        return Promise.resolve(gql({ mealPlan: plan }));
      }
      if (body.query.includes("recipes")) {
        return Promise.resolve(gql({ recipes: { items: [], pageInfo: { pageNumber: 1, pageSize: 200, totalCount: 0 } } }));
      }
      if (body.query.includes("nutrition(")) {
        return Promise.resolve(gql({ nutrition: [] }));
      }
      if (body.query.includes("userItems")) {
        return Promise.resolve(
          gql({
            userItems: {
              items: [userItem],
              pageInfo: { pageNumber: 1, pageSize: 200, totalCount: 1 },
            },
          })
        );
      }
      return Promise.resolve(
        gql({
          items: {
            items: [item],
            pageInfo: { pageNumber: 1, pageSize: 200, totalCount: 1 },
          },
        })
      );
    });
  });

  it("renders the meal plan", async () => {
    await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
    await waitFor(() => expect(screen.getByText("Plan 1")).toBeInTheDocument());
    expect(screen.getByText(/Week starting/).textContent).toContain(
      new Date(2024, 0, 1).toLocaleDateString()
    );
    expect(screen.getByText("Weekly Grid")).toBeInTheDocument();
  });

  it("generates a grocery list", async () => {
    await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
    await waitFor(() => screen.getByText("Plan 1"));
    fireEvent.click(screen.getByRole("button", { name: /create grocery list/i }));
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("generateGroceryList"))).toBe(true);
      expect(mockPush).toHaveBeenCalledWith("/member/grocery-lists/2");
    });
  });

  describe("slots, suggestions, and nutrition", () => {
    const recipe = {
      id: "5",
      name: "Chili",
      description: "Hearty",
      servings: 4,
      prepTimeMinutes: 10,
      cookTimeMinutes: 30,
      isFavorite: false,
      items: [],
      steps: [],
      categories: [],
      allergens: [],
      allergyWarnings: [],
    };

    const sourCream = {
      id: "2",
      name: "Sour Cream",
      upc12: null,
      upc14: null,
      unit: "cup",
      brand: null,
      category: null,
      nutrients: [],
      flavors: [],
    };

    const recipeWithOptional = {
      ...recipe,
      items: [
        {
          id: "40",
          quantity: 0.5,
          unit: "cup",
          isOptional: true,
          ingredient: null,
          item: sourCream,
          section: null,
          notes: null,
        },
      ],
    };

    const slot = {
      id: "20",
      dayOfWeek: 1,
      mealType: "dinner",
      recipe,
      servings: 4,
      replacementNote: "use canned beans",
      items: [
        {
          id: "30",
          item,
          ingredient: null,
          quantity: 1,
          unit: "cup",
          isFromRecipe: false,
        },
      ],
    };

    const plannedPlan = { ...plan, slots: [slot] };

    function mockDetail(opts: {
      thePlan?: object;
      aiAvailable?: boolean;
      suggestions?: object[] | null;
      // Copy-last-week fixtures: null means no previous-week plan exists.
      prevPlan?: object | null;
    } = {}) {
      // Copy-last-week fixtures: the previous week of 2024-01-01 is
      // 2023-12-25. Slot 41 carries items to exercise the item-copy path.
      const prevWeekPlan = {
        id: "99",
        name: "Prev Week",
        weekStartDate: "2023-12-25T00:00:00Z",
        isActive: false,
        slots: [
          {
            id: "40",
            dayOfWeek: 2,
            mealType: "dinner",
            recipe,
            servings: 4,
            replacementNote: null,
            items: [],
          },
          {
            id: "41",
            dayOfWeek: 3,
            mealType: "breakfast",
            recipe: null,
            servings: 1,
            replacementNote: "oatmeal",
            items: [
              {
                id: "42",
                item,
                ingredient: null,
                quantity: 1,
                unit: "cup",
                isFromRecipe: false,
              },
            ],
          },
        ],
      };
      const includePrev = opts.prevPlan !== null;
      mockFetch.mockImplementation((_, init) => {
        const body = JSON.parse((init as RequestInit).body as string);
        if (body.query.includes("mealPlans(page:")) {
          return Promise.resolve(
            gql({
              mealPlans: {
                items: includePrev
                  ? [
                      {
                        id: "99",
                        name: "Prev Week",
                        weekStartDate: "2023-12-25T00:00:00Z",
                        isActive: false,
                        slots: [],
                      },
                    ]
                  : [],
                pageInfo: { pageNumber: 1, pageSize: 100, totalCount: 1 },
              },
            })
          );
        }
        if (body.query.includes("mealPlan(id:") && body.variables?.id === "99") {
          return Promise.resolve(gql({ mealPlan: prevWeekPlan }));
        }
        // Order matters: addMealSlotItem/removeMealSlotItem contain the
        // addMealSlot/removeMealSlot prefixes.
        if (body.query.includes("addMealSlotItem")) {
          return Promise.resolve(
            gql({
              addMealSlotItem: {
                id: "31",
                quantity: 1,
                unit: "cup",
                isFromRecipe: false,
                ingredient: null,
                item: null,
              },
            })
          );
        }
        if (body.query.includes("removeMealSlotItem")) {
          return Promise.resolve(gql({ removeMealSlotItem: true }));
        }
        if (body.query.includes("addMealSlot")) {
          return Promise.resolve(
            gql({
              addMealSlot: {
                id: "21",
                dayOfWeek: body.variables.input.dayOfWeek,
                mealType: body.variables.input.mealType,
                servings: body.variables.input.servings,
                replacementNote: body.variables.input.replacementNote,
                recipe: null,
                items: [],
              },
            })
          );
        }
        if (body.query.includes("removeMealSlot")) {
          return Promise.resolve(gql({ removeMealSlot: true }));
        }
        if (body.query.includes("updateMealSlot")) {
          const input = body.variables.input;
          return Promise.resolve(
            gql({
              updateMealSlot: {
                ...slot,
                dayOfWeek: input.dayOfWeek ?? slot.dayOfWeek,
                servings: input.servings ?? slot.servings,
                replacementNote:
                  "replacementNote" in input
                    ? input.replacementNote
                    : slot.replacementNote,
                recipe:
                  "recipeId" in input && input.recipeId === null
                    ? null
                    : slot.recipe,
              },
            })
          );
        }
        if (body.query.includes("suggestMeals")) {
          return Promise.resolve(gql({ suggestMeals: opts.suggestions ?? [] }));
        }
        if (body.query.includes("aiAvailable")) {
          return Promise.resolve(gql({ aiAvailable: opts.aiAvailable ?? false }));
        }
        if (body.query.includes("recipeCategoryGroups")) {
          return Promise.resolve(
            gql({
              recipeCategoryGroups: [
                {
                  id: "1",
                  name: "Course",
                  exclusive: true,
                  displayOrder: 0,
                  categories: [
                    {
                      id: "10",
                      name: "Main",
                      group: { id: "1", name: "Course", exclusive: true, displayOrder: 0 },
                    },
                  ],
                },
              ],
            })
          );
        }
        if (body.query.includes("frequentBrands") || body.query.includes("searchBrands")) {
          return Promise.resolve(gql({ frequentBrands: [], searchBrands: [] }));
        }
        if (body.query.includes("recordSelection") || body.query.includes("recordSearch")) {
          return Promise.resolve(gql({ recordSelection: true, recordSearch: true }));
        }
        if (body.query.includes("recipeNutrition")) {
          return Promise.resolve(
            gql({
              recipeNutrition: {
                entries: [
                  { name: "Calories", unit: "kcal", amount: 320 },
                  { name: "Protein", unit: "g", amount: 24 },
                ],
                completeness: {
                  coveredMassGrams: 500,
                  totalMassGrams: 500,
                  fraction: 1,
                  unknownMassLineCount: 0,
                  unmeasurableLines: [],
                },
                warnings: [],
              },
            })
          );
        }
        // The recipe detail query contains `items(view: $view)` and
        // `steps(view: $view)` — check it before the bare `items(` branch.
        if (body.query.includes("recipe(")) {
          return Promise.resolve(gql({ recipe: recipeWithOptional }));
        }
        if (body.query.includes("items(")) {
          return Promise.resolve(gql({ items: { items: [item] } }));
        }
        if (body.query.includes("item(")) {
          return Promise.resolve(gql({ item }));
        }
        if (body.query.includes("recipes")) {
          return Promise.resolve(
            gql({ recipes: { items: [recipe], pageInfo: { pageNumber: 1, pageSize: 200, totalCount: 1 } } })
          );
        }
        if (body.query.includes("mealSlotNutrition")) {
          return Promise.resolve(
            gql({
              mealSlotNutrition: {
                entries: [
                  { name: "Calories", unit: "kcal", amount: 640 },
                  { name: "Protein", unit: "g", amount: 31 },
                ],
                completeness: {
                  coveredMassGrams: 400,
                  totalMassGrams: 400,
                  fraction: 1,
                  unknownMassLineCount: 0,
                  unmeasurableLines: [],
                },
                warnings: [],
              },
            })
          );
        }
        if (body.query.includes("mealPlanDayNutrition")) {
          return Promise.resolve(
            gql({
              mealPlanDayNutrition: {
                entries: [
                  { name: "Calories", unit: "kcal", amount: 1800 },
                  { name: "Protein", unit: "g", amount: 72 },
                ],
                completeness: {
                  coveredMassGrams: 900,
                  totalMassGrams: 900,
                  fraction: 1,
                  unknownMassLineCount: 0,
                  unmeasurableLines: [],
                },
                warnings: [],
              },
            })
          );
        }
        if (body.query.includes("userItems")) {
          return Promise.resolve(
            gql({ userItems: { items: [], pageInfo: { pageNumber: 1, pageSize: 200, totalCount: 0 } } })
          );
        }
        if (body.query.includes("generateGroceryList")) {
          return Promise.resolve(
            gql({ generateGroceryList: { id: "2", generatedAt: "2024-01-02T00:00:00Z", items: [] } })
          );
        }
        return Promise.resolve(gql({ mealPlan: opts.thePlan ?? plan }));
      });
    }

    it("opens the per-meal nutrition popup from a planned slot", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => expect(screen.getByText("Chili")).toBeInTheDocument());
      expect(screen.getByText("use canned beans")).toBeInTheDocument();
      // Nutrient text no longer litters the grid cell — it lives behind the popup.
      expect(screen.queryByText(/Calories: /)).not.toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Nutrition for Mon Dinner" }));
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByText("Monday Dinner")).toBeInTheDocument();
      expect(await within(dialog).findByText("Meal nutrition")).toBeInTheDocument();
      expect(within(dialog).getByText("640 kcal")).toBeInTheDocument();
      expect(within(dialog).getByText("Protein")).toBeInTheDocument();
      expect(within(dialog).getByText(/for this meal/)).toBeInTheDocument();
    });

    it("opens the per-day nutrition popup from the day header", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => expect(screen.getByText("Chili")).toBeInTheDocument());

      fireEvent.click(screen.getByRole("button", { name: "Mon nutrition" }));
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByText("Monday — whole day")).toBeInTheDocument();
      expect(await within(dialog).findByText("Day nutrition")).toBeInTheDocument();
      expect(within(dialog).getByText("1,800 kcal")).toBeInTheDocument();
      expect(within(dialog).getByText(/across the whole day/)).toBeInTheDocument();
    });

    it("opens the shared recipe card from a planned recipe reference", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Chili"));

      fireEvent.click(screen.getByRole("button", { name: "Chili" }));
      const dialog = await screen.findByRole("dialog");
      expect(await within(dialog).findByText("Nutrition per serving")).toBeInTheDocument();
      expect(within(dialog).getByText("320 kcal")).toBeInTheDocument();
      expect(within(dialog).getByText("40 min")).toBeInTheDocument();
      expect(within(dialog).getByText("Complete ingredient coverage")).toBeInTheDocument();
      // The recipe card is a detail view, not the meal-slot editor.
      expect(screen.queryByText("Mon - Dinner")).not.toBeInTheDocument();

      fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("opens a filled slot and saves it via one updateMealSlot mutation", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Chili"));

      fireEvent.click(screen.getByRole("button", { name: "Edit Mon Dinner" }));
      await screen.findByText("Mon - Dinner");
      // Optional-ingredients picker renders once the recipe detail loads —
      // the MUI Select renders its label text in two nodes.
      await screen.findAllByText("Include Optional Ingredients");

      fireEvent.change(screen.getByLabelText("Servings"), { target: { value: "6" } });
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => {
        const bodies = getBodies();
        const updates = bodies.filter((b) => b.query.includes("updateMealSlot"));
        expect(updates).toHaveLength(1);
        expect(updates[0].variables.slotId).toBe("20");
        expect(updates[0].variables.input.servings).toBe(6);
        // The desired item rows travel inside the same mutation — the
        // server diffs them, so the existing row keeps its id.
        expect(updates[0].variables.input.items).toEqual([
          expect.objectContaining({ itemId: "1", quantity: 1 }),
        ]);
        // No delete-and-recreate under any name.
        expect(bodies.some((b) => b.query.includes("removeMealSlot"))).toBe(false);
        expect(bodies.some((b) => b.query.includes("addMealSlot"))).toBe(false);
      });
    });

    it("adds a slot from an empty cell", async () => {
      mockDetail();
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getAllByText("Nothing planned — tap to add")[0]);
      await screen.findByText("Sun - Breakfast");
      expect(screen.queryByRole("button", { name: "Remove Slot" })).not.toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() =>
        expect(getBodies().some((b) => b.query.includes("addMealSlot"))).toBe(true)
      );
    });

    it("links Create New Recipe out to the recipes page instead of a dead-end shell", async () => {
      mockDetail();
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getAllByText("Nothing planned — tap to add")[0]);
      await screen.findByText("Sun - Breakfast");
      const link = screen.getByRole("link", { name: "+ Create New Recipe" });
      expect(link).toHaveAttribute("href", "/member/recipes?create=1");
    });

    it("asks before removing a slot, then removes it", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Chili"));

      fireEvent.click(screen.getByRole("button", { name: "Edit Mon Dinner" }));
      await screen.findByText("Mon - Dinner");
      fireEvent.click(screen.getByRole("button", { name: "Remove Slot" }));
      // The confirm dialog gates the delete — nothing is sent yet.
      expect(
        getBodies().some((b) => b.query.includes("removeMealSlot"))
      ).toBe(false);
      await screen.findByText("Remove this meal slot?");
      fireEvent.click(screen.getByRole("button", { name: "Remove" }));
      await waitFor(() =>
        expect(getBodies().some((b) => b.query.includes("removeMealSlot"))).toBe(true)
      );
    });

    it("does not remove a slot when the confirm is cancelled", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Chili"));

      fireEvent.click(screen.getByRole("button", { name: "Edit Mon Dinner" }));
      await screen.findByText("Mon - Dinner");
      fireEvent.click(screen.getByRole("button", { name: "Remove Slot" }));
      await screen.findByText("Remove this meal slot?");
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      await waitFor(() =>
        expect(screen.queryByText("Remove this meal slot?")).not.toBeInTheDocument()
      );
      expect(
        getBodies().some((b) => b.query.includes("removeMealSlot"))
      ).toBe(false);
    });

    it("suggests meals and adds a suggestion to the plan", async () => {
      mockDetail({
        aiAvailable: true,
        suggestions: [
          {
            recipe,
            dayOfWeek: 2,
            mealType: "lunch",
            reason: "Light lunch",
            usesExpiringItems: ["Spinach"],
          },
        ],
      });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getByRole("button", { name: "Suggest Meals" }));
      await screen.findByText("Suggested for your week");
      expect(screen.getByText("Light lunch")).toBeInTheDocument();
      expect(screen.getByText("uses soon: Spinach")).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Add to plan" }));
      await waitFor(() => {
        const body = getBodies().find((b) => b.query.includes("addMealSlot"));
        expect(body?.variables.input.recipeId).toBe("5");
      });
      // The card stays with explicit feedback rather than silently vanishing.
      await screen.findByText("Added to plan");
      expect(screen.queryByRole("button", { name: "Add to plan" })).not.toBeInTheDocument();
    });

    it("copies last week's meals into an empty plan without asking", async () => {
      mockDetail();
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getByRole("button", { name: "Copy Last Week" }));

      // No confirmation when the week is empty — the copy just runs.
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      await waitFor(() => {
        const adds = getBodies().filter((b) => b.query.includes("addMealSlot") && !b.query.includes("addMealSlotItem"));
        expect(adds).toHaveLength(2);
      });
      // Slot 41 carried an item — copied through updateMealSlot.
      await waitFor(() => {
        const upd = getBodies().find((b) => b.query.includes("updateMealSlot"));
        expect(upd?.variables.input.items).toHaveLength(1);
      });
      // Nothing was deleted — the week was empty.
      expect(
        getBodies().some((b) => b.query.includes("removeMealSlot") && !b.query.includes("removeMealSlotItem"))
      ).toBe(false);
      await screen.findByText("Copied 2 meals from last week.");
    });

    it("asks before replacing a non-empty week, and canceling copies nothing", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getByRole("button", { name: "Copy Last Week" }));
      const dialog = await screen.findByRole("dialog");
      expect(dialog).toHaveTextContent("replaces the 1 meal");

      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument()
      );
      expect(
        getBodies().some((b) => b.query.includes("removeMealSlot") && !b.query.includes("removeMealSlotItem"))
      ).toBe(false);
      expect(
        getBodies().some((b) => b.query.includes("addMealSlot") && !b.query.includes("addMealSlotItem"))
      ).toBe(false);
    });

    it("replaces existing meals only after confirmation", async () => {
      mockDetail({ thePlan: plannedPlan });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getByRole("button", { name: "Copy Last Week" }));
      const dialog = await screen.findByRole("dialog");
      fireEvent.click(within(dialog).getByRole("button", { name: "Copy and replace" }));

      // The existing slot is removed before last week's slots are added.
      await waitFor(() => {
        const rm = getBodies().find(
          (b) => b.query.includes("removeMealSlot") && !b.query.includes("removeMealSlotItem")
        );
        expect(rm?.variables.slotId).toBe("20");
      });
      await waitFor(() => {
        const adds = getBodies().filter((b) => b.query.includes("addMealSlot") && !b.query.includes("addMealSlotItem"));
        expect(adds).toHaveLength(2);
      });
      await screen.findByText("Copied 2 meals from last week.");
    });

    it("reports when no previous-week plan exists", async () => {
      mockDetail({ prevPlan: null });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getByRole("button", { name: "Copy Last Week" }));
      await screen.findByText("No meal plan exists for the previous week");
      expect(
        getBodies().some((b) => b.query.includes("addMealSlot") && !b.query.includes("addMealSlotItem"))
      ).toBe(false);
    });

    it("offers a print action for the week sheet", async () => {
      const printSpy = jest.spyOn(window, "print").mockImplementation(() => {});
      mockDetail();
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getByRole("button", { name: "Print" }));
      expect(printSpy).toHaveBeenCalled();
    });

    it("hides Suggest Meals when AI is unavailable", async () => {
      mockDetail({ aiAvailable: false });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));
      expect(screen.queryByRole("button", { name: "Suggest Meals" })).not.toBeInTheDocument();
    });

    it("shows the calendar date under each weekday header", async () => {
      mockDetail();
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Weekly Grid"));
      // weekStartDate is Mon 2024-01-01; until the API returns
      // weekStartDayOfWeek it resolves to 0 (Sun) — so Sun shows Jan 1
      // and the week runs through Sat Jan 7.
      expect(screen.getByText("Jan 1")).toBeInTheDocument();
      expect(screen.getByText("Jan 7")).toBeInTheDocument();
    });

    it("collapses raw engine nutrition warnings into one friendly caveat in the popup", async () => {
      mockDetail({ thePlan: plannedPlan });
      // Override just the slot-nutrition branch with a partial-data payload;
      // every other query falls through to the standard detail mock.
      const baseImpl = mockFetch.getMockImplementation();
      mockFetch.mockImplementation((input, init) => {
        const body = JSON.parse((init as RequestInit).body as string);
        if (body.query.includes("mealSlotNutrition")) {
          return Promise.resolve(
            gql({
              mealSlotNutrition: {
                entries: [{ name: "Calories", unit: "kcal", amount: 600 }],
                completeness: {
                  coveredMassGrams: 300,
                  totalMassGrams: 500,
                  fraction: 0.6,
                  unknownMassLineCount: 1,
                  unmeasurableLines: [],
                },
                warnings: [
                  'no linked item or direct nutrition for ingredient "shallot"; nutrient contribution skipped',
                  'no linked item or direct nutrition for ingredient "garlic"; nutrient contribution skipped',
                ],
              },
            })
          );
        }
        return baseImpl?.(input, init);
      });
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => expect(screen.getByText("Chili")).toBeInTheDocument());

      fireEvent.click(screen.getByRole("button", { name: "Nutrition for Mon Dinner" }));
      const dialog = await screen.findByRole("dialog");
      // Repeated raw warnings collapse into a single actionable caveat, and
      // the partial-coverage banner states the honest coverage.
      await within(dialog).findByText(/Partial nutrition/);
      expect(
        within(dialog).getAllByText("Some ingredients are not linked to nutrition data yet")
      ).toHaveLength(1);
      // The raw engine strings never reach the page.
      expect(screen.queryByText(/nutrient contribution skipped/)).not.toBeInTheDocument();
    });

    it("adds an ad-hoc item to a slot", async () => {
      mockDetail();
      await renderDetailPage(<MealPlanDetailPage params={Promise.resolve({ id: "1" })} />);
      await waitFor(() => screen.getByText("Plan 1"));

      fireEvent.click(screen.getAllByText("Nothing planned — tap to add")[0]);
      await screen.findByText("Sun - Breakfast");

      // MUI Autocomplete needs the full keystroke sequence — bare
      // fireEvent.change doesn't reach onInputChange here.
      const itemInput = screen.getByLabelText("Item");
      await userEvent.type(itemInput, "mil");
      // The 300ms debounce must elapse before the search fires.
      await waitFor(
        () => expect(getBodies().some((b) => b.query.includes("items("))).toBe(true),
        { timeout: 3000 }
      );
      const option = await screen.findByRole("option", { name: /Milk/ });
      await userEvent.click(option);

      // The picked item's inventory unit drives the field — read-only.
      const unitInput = screen.getByLabelText("Unit");
      expect(unitInput).toHaveValue("gallon");
      expect(unitInput).toHaveAttribute("readonly");

      fireEvent.change(screen.getByLabelText("Qty"), { target: { value: "2" } });
      fireEvent.click(screen.getByRole("button", { name: "Add" }));
      // The unit auto-fills from the picked item (gallon).
      await waitFor(() => expect(screen.getByText(/2 gallon/)).toBeInTheDocument());

      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => {
        const bodies = getBodies();
        expect(bodies.some((b) => b.query.includes("addMealSlot"))).toBe(true);
        expect(bodies.some((b) => b.query.includes("addMealSlotItem"))).toBe(true);
      });
    });
  });
});
