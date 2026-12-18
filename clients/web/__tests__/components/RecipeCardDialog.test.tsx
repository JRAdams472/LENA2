import "@testing-library/jest-dom";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import RecipeCardDialog, { RecipeCardButton } from "@/app/components/RecipeCardDialog";

const mockFetch = global.fetch as jest.Mock;

function gql(data: object) {
  return {
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ data }),
  };
}

function renderCard(element: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>
  );
}

const italianGroup = { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 };
const dietaryGroup = { id: "4", name: "Dietary", exclusive: false, displayOrder: 3 };
const mainIngredientGroup = { id: "5", name: "Main Ingredient", exclusive: true, displayOrder: 5 };

const recipe = {
  id: "5",
  name: "Lemon Herb Chicken",
  description: "Bright pan sauce with herbs.",
  servings: 4,
  prepTimeMinutes: 15,
  cookTimeMinutes: 25,
  isFavorite: false,
  selectionCount: 0,
  personalSelectionCount: 0,
  myRating: null,
  averageRating: null,
  ratingCount: 0,
  items: [
    {
      id: "11",
      quantity: 1.5,
      unit: "lb",
      section: "Chicken",
      displayOrder: 0,
      notes: "boneless",
      isOptional: false,
      deltaKind: null,
      item: null,
      ingredient: { id: "71", name: "chicken breast", category: null, defaultUnit: null, isActive: true },
    },
    {
      id: "12",
      quantity: 2,
      unit: "tbsp",
      section: "Chicken",
      displayOrder: 1,
      notes: null,
      isOptional: true,
      deltaKind: null,
      item: null,
      ingredient: { id: "72", name: "lemon juice", category: null, defaultUnit: null, isActive: true },
    },
  ],
  steps: [
    { id: "21", stepNumber: 2, instruction: "Rest and slice", durationMinutes: 5 },
    { id: "20", stepNumber: 1, instruction: "Sear the chicken", durationMinutes: 12 },
  ],
  categories: [
    { id: "31", name: "Italian", group: italianGroup },
    { id: "32", name: "Gluten-free", group: dietaryGroup },
    { id: "33", name: "Vegetarian", group: mainIngredientGroup },
  ],
  allergens: [
    { allergen: { id: "41", name: "Milk", description: null, isActive: true }, kind: "contains" },
  ],
  allergyWarnings: [
    {
      member: { id: "9", displayName: "Avery", firstName: null, lastName: null },
      allergen: { id: "41", name: "Milk", description: null, isActive: true },
      memberKind: "allergy",
      entityKind: "contains",
    },
  ],
};

const completeNutrition = {
  entries: [
    { name: "Calories", unit: "kcal", amount: 410 },
    { name: "Protein", unit: "g", amount: 38 },
    { name: "Carbohydrates", unit: "g", amount: 8 },
    { name: "Fat", unit: "g", amount: 22 },
    { name: "Fiber", unit: "g", amount: 1.5 },
  ],
  completeness: {
    coveredMassGrams: 640,
    totalMassGrams: 640,
    fraction: 1,
    unknownMassLineCount: 0,
    unmeasurableLines: [],
  },
  warnings: [],
};

function mockCardFetch({
  recipeData = recipe,
  nutrition = completeNutrition,
}: {
  recipeData?: object | null;
  nutrition?: object;
} = {}) {
  mockFetch.mockImplementation((_, init) => {
    const body = JSON.parse((init as RequestInit).body as string);
    if (body.query.includes("recipeNutrition")) {
      return Promise.resolve(gql({ recipeNutrition: nutrition }));
    }
    if (body.query.includes("recipe(")) {
      return Promise.resolve(gql({ recipe: recipeData }));
    }
    return Promise.resolve(gql({}));
  });
}

beforeEach(() => {
  mockFetch.mockReset();
});

describe("RecipeCardDialog", () => {
  it("opens from a recipe reference, renders complete nutrition, and closes", async () => {
    mockCardFetch();
    renderCard(<RecipeCardButton recipeId={5}>Lemon Herb Chicken</RecipeCardButton>);

    fireEvent.click(screen.getByRole("button", { name: "Lemon Herb Chicken" }));
    const dialog = await screen.findByRole("dialog");

    expect(await within(dialog).findByText("Lemon Herb Chicken")).toBeInTheDocument();
    expect(within(dialog).getByText("Bright pan sauce with herbs.")).toBeInTheDocument();
    expect(within(dialog).getByText("40 min")).toBeInTheDocument();
    expect(within(dialog).getByText("15 prep + 25 cook")).toBeInTheDocument();
    expect(within(dialog).getByText("410 kcal")).toBeInTheDocument();
    expect(within(dialog).getByTestId("recipe-card-cuisine")).toHaveTextContent("Italian");
    expect(within(dialog).getAllByTestId("recipe-card-dietary").map((c) => c.textContent)).toEqual([
      "Gluten-free",
      "Vegetarian",
    ]);
    expect(within(dialog).getByText(/Avery — Milk/)).toBeInTheDocument();
    expect(within(dialog).getByText("Complete ingredient coverage")).toBeInTheDocument();
    expect(within(dialog).queryByTestId("recipe-card-nutrition-partial")).not.toBeInTheDocument();
    expect(within(dialog).getByText("Protein")).toBeInTheDocument();
    expect(within(dialog).getByText("38 g")).toBeInTheDocument();
    expect(within(dialog).getByText("1.5 lb chicken breast")).toBeInTheDocument();
    expect(within(dialog).getByText("2 tbsp lemon juice (optional)")).toBeInTheDocument();
    expect(within(dialog).getByText("1. Sear the chicken")).toBeInTheDocument();
    expect(within(dialog).getByText("2. Rest and slice")).toBeInTheDocument();
    expect(within(dialog).getByRole("link", { name: "Open full recipe" })).toHaveAttribute(
      "href",
      "/member/recipes/5"
    );

    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("shows the honest partial-data indicator with coverage and unknown-mass detail", async () => {
    mockCardFetch({
      nutrition: {
        ...completeNutrition,
        completeness: {
          coveredMassGrams: 400,
          totalMassGrams: 640,
          fraction: 0.625,
          unknownMassLineCount: 2,
          unmeasurableLines: [
            { name: "chicken breast", quantity: 2, unit: "each", reason: "count_unit_without_weight" },
            { name: "heavy cream", quantity: 0.5, unit: "cup", reason: "volume_unit_without_conversion" },
          ],
        },
        warnings: ["cannot convert \"teaspoon\" (volume) to \"gram\" (weight) for item 12; nutrient contribution skipped"],
      },
    });
    renderCard(<RecipeCardDialog recipeId={5} onClose={jest.fn()} />);

    const indicator = await screen.findByTestId("recipe-card-nutrition-partial");
    expect(indicator).toHaveTextContent("Partial nutrition");
    expect(indicator).toHaveTextContent("63% of measurable ingredient weight is covered");
    expect(indicator).toHaveTextContent("2 ingredient lines couldn't be measured");
    // The unmeasurable lines are named, with quantities and corrective actions —
    // the user never guesses which lines need portion data.
    const list = screen.getByTestId("recipe-card-nutrition-unmeasurable");
    expect(list).toHaveTextContent("2 each — chicken breast");
    expect(list).toHaveTextContent("add a portion weight or net weight");
    expect(list).toHaveTextContent("0.5 cup — heavy cream");
    expect(list).toHaveTextContent("add a portion weight");
    expect(
      screen.getByText("Some count or volume lines need portion weights before they can be counted")
    ).toBeInTheDocument();
    expect(screen.queryByText(/item 12/)).not.toBeInTheDocument();
    expect(screen.queryByText("Complete ingredient coverage")).not.toBeInTheDocument();
  });

  it("renders the missing-nutrition state instead of implying zero calories", async () => {
    mockCardFetch({
      nutrition: {
        entries: [],
        completeness: {
          coveredMassGrams: 0,
          totalMassGrams: 0,
          fraction: 0,
          unknownMassLineCount: 0,
          unmeasurableLines: [],
        },
        warnings: [],
      },
    });
    renderCard(<RecipeCardDialog recipeId={5} onClose={jest.fn()} />);

    expect(await screen.findByTestId("recipe-card-nutrition-empty")).toHaveTextContent(
      "No nutrition data yet"
    );
    expect(screen.getByText("No data")).toBeInTheDocument();
    expect(screen.queryByTestId("recipe-card-nutrition-partial")).not.toBeInTheDocument();
  });

  it("renders sparse recipes with explicit empty states", async () => {
    mockCardFetch({
      recipeData: {
        ...recipe,
        description: null,
        servings: null,
        prepTimeMinutes: null,
        cookTimeMinutes: null,
        items: [],
        steps: [],
        categories: [],
        allergens: [],
        allergyWarnings: [],
      },
    });
    renderCard(<RecipeCardDialog recipeId={5} onClose={jest.fn()} />);

    expect(await screen.findByText("No cuisine or dietary tags yet")).toBeInTheDocument();
    expect(screen.getByText("Timing not specified")).toBeInTheDocument();
    expect(screen.getByText("No ingredients listed yet")).toBeInTheDocument();
    expect(screen.getByText("No steps written yet")).toBeInTheDocument();
    expect(screen.getByTestId("allergen-flags-empty")).toHaveTextContent("No allergen information");
  });

  it("shows an error when the recipe cannot be loaded", async () => {
    mockCardFetch({ recipeData: null });
    renderCard(<RecipeCardDialog recipeId={5} onClose={jest.fn()} />);

    expect(await screen.findByText("Recipe 5 not found")).toBeInTheDocument();
  });
});
