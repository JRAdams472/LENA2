import "@testing-library/jest-dom";
import {
  act,
  render,
  screen,
  fireEvent,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import RecipesPage from "@/app/member/recipes/page";
import RecipeDetailPage from "@/app/member/recipes/[id]/page";

jest.mock("../../../app/auth/useMe");
import { useMe } from "../../../app/auth/useMe";

const mockedUseMe = useMe as jest.Mock;

const mockFetch = global.fetch as jest.Mock;

jest.mock("next/navigation", () => ({
  useRouter: jest.fn(() => ({ push: jest.fn() })),
  useParams: jest.fn(() => ({ id: "1" })),
  usePathname: jest.fn(() => "/member/recipes"),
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
    JSON.parse((c[1] as RequestInit).body as string),
  );
}

function renderPage(element: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>,
  );
}

const recipe = {
  id: "1",
  name: "Pasta",
  description: "Delicious",
  servings: 2,
  prepTimeMinutes: 10,
  cookTimeMinutes: 20,
  isFavorite: false,
  isActive: true,
  items: [],
  steps: [{ stepNumber: 1, instruction: "Boil water" }],
  myRating: 4,
  averageRating: 4.25,
  ratingCount: 4,
  categories: [
    {
      id: "22",
      name: "Italian",
      group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 },
    },
  ],
};

const recipeNutrition = {
  entries: [
    { name: "Calories", unit: "kcal", amount: 410 },
    { name: "Protein", unit: "g", amount: 32 },
  ],
  completeness: {
    coveredMassGrams: 500,
    totalMassGrams: 500,
    fraction: 1,
    unknownMassLineCount: 0,
    unmeasurableLines: [],
  },
  warnings: [],
};

const categoryGroups = {
  recipeCategoryGroups: [
    {
      id: "3",
      name: "Cuisine",
      exclusive: true,
      displayOrder: 6,
      categories: [
        {
          id: "21",
          name: "Mexican",
          group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 },
        },
        {
          id: "22",
          name: "Italian",
          group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 },
        },
      ],
    },
    {
      id: "2",
      name: "Dish Type",
      exclusive: false,
      displayOrder: 2,
      categories: [
        {
          id: "40",
          name: "Soup",
          group: {
            id: "2",
            name: "Dish Type",
            exclusive: false,
            displayOrder: 2,
          },
        },
      ],
    },
  ],
};

beforeEach(() => {
  mockFetch.mockReset();
  jest.spyOn(window, "confirm").mockReturnValue(true);
});

afterEach(() => {
  jest.restoreAllMocks();
});

describe("recipes page", () => {
  let scanImportAvailable = false;

  beforeEach(() => {
    scanImportAvailable = false;
    mockedUseMe.mockReturnValue({
      me: { role: "admin" },
      isAdmin: true,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recipeScanImportAvailable")) {
        return Promise.resolve(
          gql({ recipeScanImportAvailable: scanImportAvailable }),
        );
      }
      if (body.query.includes("createRecipe")) {
        return Promise.resolve(
          gql({ createRecipe: { ...recipe, id: "2", name: "Pizza" } }),
        );
      }
      if (body.query.includes("updateRecipe")) {
        return Promise.resolve(
          gql({ updateRecipe: { ...recipe, name: "Pasta Updated" } }),
        );
      }
      if (body.query.includes("deleteRecipe")) {
        return Promise.resolve(gql({ deleteRecipe: true }));
      }
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(gql({ recipe: recipe }));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });
  });

  it("lists recipes", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.getByText("10 min")).toBeInTheDocument();
    expect(screen.getByText("20 min")).toBeInTheDocument();
  });

  it("hides scan upload when the server capability is disabled", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(
      screen.queryByRole("button", { name: "Upload Recipe Scan" }),
    ).not.toBeInTheDocument();
  });

  it("shows scan upload to admins when the server capability is enabled", async () => {
    scanImportAvailable = true;
    renderPage(<RecipesPage />);
    const button = await screen.findByRole("button", {
      name: "Upload Recipe Scan",
    });
    fireEvent.click(button);
    expect(
      await screen.findByText("Choose a PNG, JPG, or PDF recipe scan.", {
        exact: false,
      }),
    ).toBeInTheDocument();
  });

  it("creates a recipe", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => screen.getByText("Pasta"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Pizza" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("createRecipe"))).toBe(
        true,
      );
    });
  });

  it("edits a recipe's details", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => screen.getByText("Pasta"));
    const row = screen.getByText("Pasta").closest("tr")!;
    // Metadata editing moved to an explicit "Details" action — "Manage"
    // is the content editor.
    fireEvent.click(within(row).getByRole("button", { name: "Details" }));
    await screen.findByText("Recipe Details");
    fireEvent.change(await screen.findByLabelText("Name"), {
      target: { value: "Pasta Updated" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) => b.query.includes("updateRecipe") && b.variables.id === "1",
        ),
      ).toBe(true);
    });
  });

  it("opens the create dialog when linked with ?create=1", async () => {
    window.history.pushState({}, "", "/member/recipes?create=1");
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByText("Create Recipe")).toBeInTheDocument(),
    );
    window.history.pushState({}, "", "/member/recipes");
  });

  it("deletes a recipe", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => screen.getByText("Pasta"));
    const row = screen.getByText("Pasta").closest("tr")!;
    fireEvent.click(row.querySelector('[data-testid="row-delete-button"]')!);
    fireEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", {
        name: "Delete",
      }),
    );
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) => b.query.includes("deleteRecipe") && b.variables.id === "1",
        ),
      ).toBe(true);
    });
  });

  it("opens the recipe card with nutrition, ingredients, and steps from the name and description cells", async () => {
    const detailed = {
      ...recipe,
      items: [
        {
          id: "11",
          quantity: 2,
          unit: "cups",
          section: "For the sauce",
          displayOrder: 0,
          notes: null,
          isOptional: false,
          deltaKind: null,
          item: { id: "5", name: "Flour", brand: { id: "1", name: "Ahold" } },
          ingredient: null,
        },
        {
          id: "12",
          quantity: 1,
          unit: "tsp",
          section: null,
          displayOrder: 1,
          notes: null,
          isOptional: true,
          deltaKind: null,
          item: null,
          ingredient: { id: "7", name: "salt" },
        },
      ],
      steps: [
        { stepNumber: 2, instruction: "Serve", durationMinutes: null },
        { stepNumber: 1, instruction: "Boil water", durationMinutes: 10 },
      ],
    };
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(gql({ recipe: detailed }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });

    renderPage(<RecipesPage />);
    // Name cell opens the preview.
    fireEvent.click(await screen.findByRole("button", { name: "Pasta" }));
    await screen.findByText("For the sauce");
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText("30 min")).toBeInTheDocument();
    expect(within(dialog).getByText("410 kcal")).toBeInTheDocument();
    expect(within(dialog).getByTestId("recipe-card-cuisine")).toHaveTextContent(
      "Italian",
    );
    expect(
      within(dialog).getByText("Complete ingredient coverage"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("Ingredients")).toBeInTheDocument();
    expect(
      within(dialog).getByText("2 cups Ahold — Flour"),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText("1 tsp salt (optional)"),
    ).toBeInTheDocument();
    // Steps sorted by stepNumber, duration shown as secondary.
    expect(within(dialog).getByText("1. Boil water")).toBeInTheDocument();
    expect(within(dialog).getByText("10 min")).toBeInTheDocument();
    expect(within(dialog).getByText("2. Serve")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );

    // Description cell opens the same preview.
    fireEvent.click(screen.getByRole("button", { name: "Delicious" }));
    await waitFor(() => expect(screen.getByRole("dialog")).toBeInTheDocument());
  });

  it("offers cocktail ideas to a 21+ user and applies the in-stock toggle", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: "1985-06-20" },
      isAdmin: false,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("aiAvailable")) {
        return Promise.resolve(gql({ aiAvailable: true }));
      }
      if (body.query.includes("suggestCocktails")) {
        return Promise.resolve(
          gql({
            suggestCocktails: [
              {
                recipe: { ...recipe, name: "Margarita" },
                reason: "citrus on hand",
                missingIngredients: [],
              },
            ],
          }),
        );
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });

    renderPage(<RecipesPage />);
    fireEvent.click(
      await screen.findByRole("button", { name: /cocktail ideas/i }),
    );
    await waitFor(() => screen.getByText("Margarita"));
    expect(screen.getByText("In stock")).toBeInTheDocument();
    expect(screen.getByText("citrus on hand")).toBeInTheDocument();

    fireEvent.click(screen.getByLabelText(/Only what I can make/i));
    await waitFor(() =>
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("suggestCocktails") &&
            b.variables.inStockOnly === true,
        ),
      ).toBe(true),
    );
  });

  it("hides the semantic toggle when embeddings aren't configured", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.queryByLabelText("Semantic")).not.toBeInTheDocument();
  });

  it("sends searchMode=semantic when the toggle is on", async () => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("semanticSearchAvailable")) {
        return Promise.resolve(gql({ semanticSearchAvailable: true }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });

    renderPage(<RecipesPage />);
    fireEvent.click(await screen.findByLabelText("Semantic"));
    fireEvent.change(screen.getByLabelText("Search"), {
      target: { value: "cozy stew" },
    });
    await waitFor(() =>
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("recipes(") &&
            b.variables.searchMode === "semantic",
        ),
      ).toBe(true),
    );
  });

  it("shows the describe hint instead of the list when semantic is on with no search", async () => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("semanticSearchAvailable")) {
        return Promise.resolve(gql({ semanticSearchAvailable: true }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });

    renderPage(<RecipesPage />);
    fireEvent.click(await screen.findByLabelText("Semantic"));
    await waitFor(() =>
      expect(
        screen.getByText(/Describe what you're in the mood for/),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });
});

describe("recipe detail page", () => {
  beforeEach(() => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("searchBrands")) {
        return Promise.resolve(
          gql({ searchBrands: [{ id: "1", name: "DairyCo" }] }),
        );
      }
      if (body.query.includes("updateRecipe")) {
        return Promise.resolve(gql({ updateRecipe: recipe }));
      }
      if (body.query.includes("rateRecipe")) {
        return Promise.resolve(
          gql({ rateRecipe: { ...recipe, myRating: 5, ratingCount: 5 } }),
        );
      }
      if (body.query.includes("recordView")) {
        return Promise.resolve(gql({ recordView: true }));
      }
      if (body.query.includes("setRecipeCategories")) {
        return Promise.resolve(gql({ setRecipeCategories: recipe }));
      }
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(gql({ recipe: recipe }));
      }
      return Promise.resolve(gql({ recipe: recipe }));
    });
  });

  it("renders the recipe", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.getByText("Delicious")).toBeInTheDocument();
    expect(screen.getByText("1.")).toBeInTheDocument();
    expect(screen.getByText("Boil water")).toBeInTheDocument();
  });

  it("shows the rating summary and rates the recipe", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.getByText(/4\.3 avg · 4 ratings/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("radio", { name: "5 Stars" }));
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("rateRecipe") &&
            b.variables.recipeId === "1" &&
            b.variables.rating === 5,
        ),
      ).toBe(true);
    });
  });

  it("opens the nutrition dialog with per-serving totals", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: /nutrition/i }));
    await waitFor(() =>
      expect(screen.getByTestId("nutrition-panel-calories")).toHaveTextContent(
        "410 kcal",
      ),
    );
    expect(screen.getByText("Nutrition per serving")).toBeInTheDocument();
    expect(
      getBodies().some(
        (b) =>
          b.query.includes("recipeNutrition") && b.variables.recipeId === "1",
      ),
    ).toBe(true);
  });

  it("shows per-line calorie estimates in the ingredients table", async () => {
    const withItems = {
      ...recipe,
      items: [
        {
          id: "101",
          item: null,
          ingredient: { id: "11", name: "eggs" },
          quantity: 9,
          unit: "each",
          section: null,
          displayOrder: 0,
          notes: null,
          isOptional: false,
          deltaKind: null,
        },
        {
          id: "102",
          item: null,
          ingredient: { id: "12", name: "mystery powder" },
          quantity: 2,
          unit: "cup",
          section: null,
          displayOrder: 1,
          notes: null,
          isOptional: false,
          deltaKind: null,
        },
      ],
    };
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(
          gql({
            recipeNutrition: {
              ...recipeNutrition,
              lineEstimates: [
                {
                  recipeItemId: "101",
                  name: "eggs",
                  quantity: 9,
                  unit: "each",
                  calories: 648,
                },
              ],
            },
          }),
        );
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(gql({ recipe: withItems }));
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("eggs")).toBeInTheDocument());
    expect(screen.getByText("Est. kcal")).toBeInTheDocument();
    // The eggs line carries its estimate; the unmeasured line shows a dash.
    const eggRow = screen.getByText("eggs").closest("tr")!;
    expect(within(eggRow).getByText("648")).toBeInTheDocument();
    const mysteryRow = screen.getByText("mystery powder").closest("tr")!;
    expect(within(mysteryRow).getByText("—")).toBeInTheDocument();
  });

  it("adds a step at the end by default", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Pasta"));
    fireEvent.change(screen.getByLabelText("Instruction"), {
      target: { value: "Drain pasta" },
    });
    fireEvent.click(screen.getByRole("button", { name: /add step/i }));
    await waitFor(() => {
      const body = getBodies().find((b) => b.query.includes("updateRecipe"));
      expect(body).toBeTruthy();
      expect(body!.variables.input.steps).toEqual([
        expect.objectContaining({ stepNumber: 1, instruction: "Boil water" }),
        expect.objectContaining({ stepNumber: 2, instruction: "Drain pasta" }),
      ]);
    });
  });

  it("inserts a step before an existing one and renumbers the rest", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Pasta"));
    // "Position" defaults to "At the end" — move it to the beginning.
    fireEvent.mouseDown(screen.getByLabelText("Position"));
    fireEvent.click(
      await screen.findByRole("option", { name: "At the beginning" }),
    );
    fireEvent.change(screen.getByLabelText("Instruction"), {
      target: { value: "Mise en place" },
    });
    fireEvent.click(screen.getByRole("button", { name: /add step/i }));
    await waitFor(() => {
      const body = getBodies().find((b) => b.query.includes("updateRecipe"));
      expect(body).toBeTruthy();
      expect(body!.variables.input.steps).toEqual([
        expect.objectContaining({
          stepNumber: 1,
          instruction: "Mise en place",
        }),
        expect.objectContaining({ stepNumber: 2, instruction: "Boil water" }),
      ]);
    });
  });

  it("keeps the first added step when adding a second one", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "admin" },
      isAdmin: true,
      isLoading: false,
    });
    // Stateful server: updateRecipe replaces the step list, recipe queries
    // reflect whatever was last written — matching real server behavior.
    let serverSteps = [
      { stepNumber: 1, instruction: "Boil water", durationMinutes: 10 },
    ];
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("updateRecipe")) {
        serverSteps = body.variables.input.steps.map(
          (s: { stepNumber: number; instruction: string }) => ({
            stepNumber: s.stepNumber,
            instruction: s.instruction,
            durationMinutes: null,
          }),
        );
        return Promise.resolve(gql({ updateRecipe: recipe }));
      }
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(
          gql({ recipe: { ...recipe, steps: serverSteps } }),
        );
      }
      return Promise.resolve(gql({ recipe: { ...recipe, steps: serverSteps } }));
    });

    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Pasta"));

    // Add step A at the end.
    fireEvent.change(screen.getByLabelText("Instruction"), {
      target: { value: "Drain pasta" },
    });
    fireEvent.click(screen.getByRole("button", { name: /add step/i }));
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("updateRecipe")),
      ).toBe(true),
    );
    // Let the post-mutation refetches settle before the second add.
    await waitFor(() => screen.getByText("Drain pasta"));
    await act(async () => {});

    // Add step B at the end — the payload must still carry step A.
    fireEvent.change(screen.getByLabelText("Instruction"), {
      target: { value: "Serve" },
    });
    fireEvent.click(screen.getByRole("button", { name: /add step/i }));
    await waitFor(() => {
      const updates = getBodies().filter((b) =>
        b.query.includes("updateRecipe"),
      );
      expect(updates.length).toBe(2);
      expect(updates[1].variables.input.steps).toEqual([
        expect.objectContaining({ stepNumber: 1, instruction: "Boil water" }),
        expect.objectContaining({ stepNumber: 2, instruction: "Drain pasta" }),
        expect.objectContaining({ stepNumber: 3, instruction: "Serve" }),
      ]);
    });
  });

  it("warns on page unload while household tweaks are unsaved", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", household: { id: "7" } },
      isAdmin: false,
      isLoading: false,
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Boil water"));

    // Clean draft → the beforeunload handler stays out of the way.
    let evt = new Event("beforeunload", { cancelable: true });
    fireEvent(window, evt);
    expect(evt.defaultPrevented).toBe(false);

    // Apply a tweak so the draft diverges from the saved delta.
    fireEvent.click(screen.getByRole("button", { name: "Tweak" }));
    fireEvent.click(await screen.findByRole("button", { name: "Apply tweak" }));
    await screen.findByText("Unsaved changes");

    evt = new Event("beforeunload", { cancelable: true });
    fireEvent(window, evt);
    expect(evt.defaultPrevented).toBe(true);

    // Restore the admin default the detail describe relies on.
    mockedUseMe.mockReturnValue({
      me: { role: "admin" },
      isAdmin: true,
      isLoading: false,
    });
  });

  it("deletes a step", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Boil water"));
    const stepRow = screen
      .getByText("Boil water")
      .closest("[class*=MuiBox-root]") as HTMLElement;
    const deleteButton = stepRow?.querySelectorAll("button")[1];
    if (deleteButton) fireEvent.click(deleteButton);
    fireEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", {
        name: "Delete",
      }),
    );
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("updateRecipe"))).toBe(
        true,
      );
    });
  });

  it("offers wine pairing suggestions for a 21+ user", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: "1990-01-15" },
      isAdmin: false,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("aiAvailable")) {
        return Promise.resolve(gql({ aiAvailable: true }));
      }
      if (body.query.includes("suggestPairings")) {
        return Promise.resolve(
          gql({
            suggestPairings: [
              {
                bottleId: "501",
                name: "Ridge 2019",
                reason: "tannins cut the fat",
                inCellar: true,
              },
              {
                bottleId: null,
                name: "off-dry Riesling",
                reason: "acidity lifts the sauce",
                inCellar: false,
              },
            ],
          }),
        );
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recordView")) {
        return Promise.resolve(gql({ recordView: true }));
      }
      return Promise.resolve(gql({ recipe: recipe }));
    });

    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Pasta"));
    fireEvent.click(
      await screen.findByRole("button", { name: /suggest wine pairing/i }),
    );
    await waitFor(() => screen.getByText(/Ridge 2019 — tannins cut the fat/));
    expect(screen.getByText("In your cellar")).toBeInTheDocument();
    expect(screen.getByText(/off-dry Riesling/)).toBeInTheDocument();
    const call = getBodies().find((b) => b.query.includes("suggestPairings"))!;
    expect(call.variables.recipeId).toBe("1");
  });

  it("hides the pairing button without a 21+ birthdate", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: null },
      isAdmin: false,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("aiAvailable")) {
        return Promise.resolve(gql({ aiAvailable: true }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recordView")) {
        return Promise.resolve(gql({ recordView: true }));
      }
      return Promise.resolve(gql({ recipe: recipe }));
    });

    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Pasta"));
    expect(
      screen.queryByRole("button", { name: /suggest wine pairing/i }),
    ).not.toBeInTheDocument();
  });
});

describe("recipe categories", () => {
  beforeEach(() => {
    mockedUseMe.mockReturnValue({
      me: { role: "admin" },
      isAdmin: true,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recordView")) {
        return Promise.resolve(gql({ recordView: true }));
      }
      if (body.query.includes("setRecipeCategories")) {
        return Promise.resolve(gql({ setRecipeCategories: recipe }));
      }
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(gql({ recipe: recipe }));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });
  });

  it("renders the category filter bar on the recipes page", async () => {
    renderPage(<RecipesPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    // One Select per group — outlined MUI labels render in a legend, so query by text.
    expect(screen.getAllByText("Cuisine").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Dish Type").length).toBeGreaterThan(0);
  });

  it("renders category chips and the picker on the detail page", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() =>
      expect(screen.getByText("Cuisine: Italian")).toBeInTheDocument(),
    );
    // Exclusive group renders radios labeled "pick one".
    expect(screen.getByText(/pick one/i)).toBeInTheDocument();
    expect(screen.getByLabelText("Mexican")).toBeInTheDocument();
    // Non-exclusive group renders a checkbox.
    expect(screen.getByLabelText("Soup")).toBeInTheDocument();
  });

  it("records a view when the detail page opens", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("recordView") &&
            b.variables?.entityType === "recipe",
        ),
      ).toBe(true);
    });
  });

  it("assigns a category via setRecipeCategories", async () => {
    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByLabelText("Mexican"));
    fireEvent.click(screen.getByLabelText("Mexican"));
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("setRecipeCategories") &&
            b.variables?.recipeId === "1" &&
            b.variables?.categoryIds?.includes("21"),
        ),
      ).toBe(true);
    });
  });

  it("shows members read-only chips and never fetches the picker taxonomy", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member" },
      isAdmin: false,
      isLoading: false,
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() =>
      expect(screen.getByText("Cuisine: Italian")).toBeInTheDocument(),
    );
    expect(screen.queryByText(/pick one/i)).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Mexican")).not.toBeInTheDocument();
    expect(
      getBodies().every((b) => !b.query.includes("recipeCategoryGroups")),
    ).toBe(true);
  });
});

describe("alcohol age gate", () => {
  const listMocks = (aiAvailable: boolean) => {
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("aiAvailable")) {
        return Promise.resolve(gql({ aiAvailable }));
      }
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(gql({ recipe }));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });
  };

  it("shows the 21+ hint and hides Cocktail ideas when birthdate is missing", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: null },
      isAdmin: false,
      isLoading: false,
    });
    listMocks(true);
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByTestId("alcohol-gate-hint")).toBeInTheDocument(),
    );
    expect(
      screen.queryByRole("button", { name: /cocktail ideas/i }),
    ).not.toBeInTheDocument();
  });

  it("shows the 21+ hint on the recipe detail when birthdate is missing", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: null },
      isAdmin: false,
      isLoading: false,
    });
    listMocks(true);
    renderPage(<RecipeDetailPage />);
    await waitFor(() => screen.getByText("Pasta"));
    await waitFor(() =>
      expect(screen.getByTestId("alcohol-gate-hint")).toBeInTheDocument(),
    );
    expect(
      screen.queryByRole("button", { name: /suggest wine pairing/i }),
    ).not.toBeInTheDocument();
  });

  it("shows Cocktail ideas and no hint for a 21+ user", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: "1990-01-01" },
      isAdmin: false,
      isLoading: false,
    });
    listMocks(true);
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /cocktail ideas/i }),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByTestId("alcohol-gate-hint")).not.toBeInTheDocument();
  });

  it("shows neither hint nor button when AI is unavailable", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "member", birthdate: null },
      isAdmin: false,
      isLoading: false,
    });
    listMocks(false);
    renderPage(<RecipesPage />);
    await waitFor(() => screen.getByText("Pasta"));
    expect(screen.queryByTestId("alcohol-gate-hint")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /cocktail ideas/i }),
    ).not.toBeInTheDocument();
  });
});

describe("ingredient-aware preferred-item picker (LEN-240)", () => {
  const matzoMeal = {
    ingredientID: 55,
    id: "55",
    name: "matzo meal",
    category: null,
    defaultUnit: null,
    isActive: true,
  };
  const linked = [
    {
      id: "201",
      name: "Manischewitz Matzo Meal",
      brand: { id: "11", name: "Manischewitz" },
    },
    {
      id: "202",
      name: "Yehuda Matzo Meal",
      brand: { id: "12", name: "Yehuda" },
    },
  ];
  const catalog = [
    {
      id: "301",
      name: "Mango Juice Blend",
      brand: { id: "13", name: "Florida's Natural" },
    },
    {
      id: "201",
      name: "Manischewitz Matzo Meal",
      brand: { id: "11", name: "Manischewitz" },
    },
  ];

  function setupDetail() {
    mockedUseMe.mockReturnValue({
      me: { role: "admin" },
      isAdmin: true,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("itemsByIngredient")) {
        return Promise.resolve(gql({ itemsByIngredient: linked }));
      }
      if (body.query.includes("ingredients(")) {
        return Promise.resolve(
          gql({
            ingredients: {
              items: [matzoMeal],
              pageInfo: { pageNumber: 1, pageSize: 20, totalCount: 1 },
            },
          }),
        );
      }
      if (body.query.includes("recipe(")) {
        return Promise.resolve(gql({ recipe: recipe }));
      }
      if (body.query.includes("items(")) {
        return Promise.resolve(
          gql({
            items: {
              items: catalog,
              pageInfo: { pageNumber: 1, pageSize: 50, totalCount: 2 },
            },
          }),
        );
      }
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(gql({ recipe: recipe }));
    });
    renderPage(<RecipeDetailPage />);
  }

  async function selectMatzoMeal() {
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    const ingBox = screen.getAllByLabelText("Ingredient")[0];
    fireEvent.mouseDown(ingBox);
    fireEvent.change(ingBox, { target: { value: "matzo" } });
    const opt = await screen.findByText("matzo meal", { selector: "li" });
    fireEvent.click(opt);
  }

  it("surfaces ingredient-linked items first, before catalog matches", async () => {
    setupDetail();
    await selectMatzoMeal();
    const brandBox = screen.getByLabelText(
      "Preferred brand (optional)",
    ) as HTMLInputElement;
    act(() => brandBox.focus());
    fireEvent.change(brandBox, { target: { value: "ma" } });
    let texts: (string | null)[] = [];
    await waitFor(
      () => {
        const options = within(
          document.querySelector(".MuiAutocomplete-popper") as HTMLElement,
        ).queryAllByRole("option");
        texts = options.map((o) => o.textContent);
        // wait until the catalog search resolves too, not just the linked rows
        expect(texts.some((t) => t?.includes("Mango Juice Blend"))).toBe(true);
      },
      { timeout: 3000 },
    );
    expect(texts[0]).toContain("Manischewitz Matzo Meal");
    expect(texts[1]).toContain("Yehuda Matzo Meal");
    // catalog item deduped: the linked Manischewitz row appears once
    expect(
      texts.filter((t) => t?.includes("Manischewitz Matzo Meal")),
    ).toHaveLength(1);
    expect(texts.some((t) => t?.includes("Mango Juice Blend"))).toBe(true);
  });

  it("shows linked items with no typed text at all", async () => {
    setupDetail();
    await selectMatzoMeal();
    const brandBox = screen.getByLabelText("Preferred brand (optional)");
    fireEvent.mouseDown(brandBox);
    await waitFor(
      () => {
        const popper = document.querySelector(".MuiAutocomplete-popper");
        expect(popper?.textContent).toContain("Manischewitz Matzo Meal");
      },
      { timeout: 3000 },
    );
  });

  it("falls back to plain catalog search when no ingredient is selected", async () => {
    setupDetail();
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    const brandBox = screen.getByLabelText(
      "Preferred brand (optional)",
    ) as HTMLInputElement;
    act(() => brandBox.focus());
    fireEvent.change(brandBox, { target: { value: "mango" } });
    await waitFor(
      () => {
        const popper = document.querySelector(".MuiAutocomplete-popper");
        expect(popper?.textContent).toContain("Mango Juice Blend");
      },
      { timeout: 3000 },
    );
    // no linked query fired without an ingredient selected
    expect(getBodies().some((b) => b.query.includes("itemsByIngredient"))).toBe(
      false,
    );
  });
});

describe("household recipe visibility affordances (LEN-254)", () => {
  const publicRecipe = {
    ...recipe,
    id: "1",
    name: "Public Pasta",
    householdId: null,
    status: "approved",
  };
  const ownRecipe = {
    ...recipe,
    id: "2",
    name: "Family Soup",
    householdId: "42",
    status: "private",
  };
  const pendingRecipe = {
    ...recipe,
    id: "3",
    name: "Pending Pie",
    householdId: "42",
    status: "pending",
  };

  function mockMemberList(items: object[]) {
    mockedUseMe.mockReturnValue({
      me: { role: "member" },
      isAdmin: false,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items,
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: items.length },
          },
        }),
      );
    });
  }

  it("member sees write affordances only on own household rows", async () => {
    mockMemberList([publicRecipe, ownRecipe]);
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByText("Family Soup")).toBeInTheDocument(),
    );
    // Own household row: Details + Manage present.
    const ownRow = screen.getByText("Family Soup").closest("tr")!;
    expect(within(ownRow as HTMLElement).getByText("Details")).toBeInTheDocument();
    expect(within(ownRow as HTMLElement).getByText("Manage")).toBeInTheDocument();
    expect(
      within(ownRow as HTMLElement).getByTestId("row-delete-button"),
    ).toBeInTheDocument();
    // Public row: all write affordances hidden for a member.
    const pubRow = screen.getByText("Public Pasta").closest("tr")!;
    expect(within(pubRow as HTMLElement).queryByText("Details")).not.toBeInTheDocument();
    expect(within(pubRow as HTMLElement).queryByText("Manage")).not.toBeInTheDocument();
    expect(
      within(pubRow as HTMLElement).queryByTestId("row-delete-button"),
    ).not.toBeInTheDocument();
  });

  it("pending household rows are write-locked but badged", async () => {
    mockMemberList([pendingRecipe]);
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByText("Pending Pie")).toBeInTheDocument(),
    );
    expect(screen.getByText("Pending")).toBeInTheDocument();
    const row = screen.getByText("Pending Pie").closest("tr")!;
    expect(within(row as HTMLElement).queryByText("Manage")).not.toBeInTheDocument();
    expect(
      within(row as HTMLElement).queryByTestId("row-delete-button"),
    ).not.toBeInTheDocument();
  });

  it("private rows carry the Private badge", async () => {
    mockMemberList([ownRecipe, publicRecipe]);
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByText("Family Soup")).toBeInTheDocument(),
    );
    expect(screen.getByText("Private")).toBeInTheDocument();
    // Exactly one badge — the public row has none.
    expect(screen.getAllByTestId("visibility-badge")).toHaveLength(1);
  });

  it("household switch passes householdOnly to the query", async () => {
    mockMemberList([ownRecipe]);
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByText("Family Soup")).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByLabelText("Household"));
    await waitFor(() => {
      const bodies = getBodies().filter((b) =>
        (b.query as string).includes("recipes("),
      );
      expect(
        bodies.some((b) => b.variables.householdOnly === true),
      ).toBe(true);
    });
  });

  it("admin sees write affordances on public rows", async () => {
    mockedUseMe.mockReturnValue({
      me: { role: "admin" },
      isAdmin: true,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recipeCategoryGroups")) {
        return Promise.resolve(gql(categoryGroups));
      }
      return Promise.resolve(
        gql({
          recipes: {
            items: [publicRecipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        }),
      );
    });
    renderPage(<RecipesPage />);
    await waitFor(() =>
      expect(screen.getByText("Public Pasta")).toBeInTheDocument(),
    );
    const row = screen.getByText("Public Pasta").closest("tr")!;
    expect(within(row as HTMLElement).getByText("Manage")).toBeInTheDocument();
    expect(
      within(row as HTMLElement).getByTestId("row-delete-button"),
    ).toBeInTheDocument();
  });
});

describe("recipe detail page ownership editing (LEN-254)", () => {
  function mockDetailAs(role: string, isAdmin: boolean, rec: object) {
    mockedUseMe.mockReturnValue({
      me: { role },
      isAdmin,
      isLoading: false,
    });
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("recipeNutrition")) {
        return Promise.resolve(gql({ recipeNutrition }));
      }
      if (body.query.includes("recordView")) {
        return Promise.resolve(gql({ recordView: true }));
      }
      return Promise.resolve(gql({ recipe: rec }));
    });
  }

  it("member sees step edit controls on their household recipe", async () => {
    mockDetailAs("member", false, {
      ...recipe,
      householdId: "42",
      status: "private",
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.getByText("Private")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Edit" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Tweak" })).not.toBeInTheDocument();
  });

  it("member sees no edit controls on a public recipe", async () => {
    mockDetailAs("member", false, {
      ...recipe,
      householdId: null,
      status: "approved",
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByText("Private")).not.toBeInTheDocument();
  });

  it("pending household recipe shows the pending badge and locks editing", async () => {
    mockDetailAs("member", false, {
      ...recipe,
      householdId: "42",
      status: "pending",
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.getByText("Pending review")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
  });

  it("admin keeps edit controls on public recipes", async () => {
    mockDetailAs("admin", true, {
      ...recipe,
      householdId: null,
      status: "approved",
    });
    renderPage(<RecipeDetailPage />);
    await waitFor(() => expect(screen.getByText("Pasta")).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Edit" })).toBeInTheDocument();
  });
});
