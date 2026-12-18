import "@testing-library/jest-dom";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import RecipeAutocomplete from "@/app/components/RecipeAutocomplete";

const mockFetch = global.fetch as jest.Mock;

function gql(data: object) {
  return {
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ data }),
  };
}

const recipe = {
  id: "5",
  name: "Chili",
  description: "Hearty",
  servings: 4,
  prepTimeMinutes: 10,
  cookTimeMinutes: 30,
  isFavorite: false,
  selectionCount: 0,
  personalSelectionCount: 0,
  myRating: null,
  averageRating: null,
  ratingCount: 0,
  items: [],
  steps: [],
  categories: [],
  allergens: [],
  allergyWarnings: [],
};

beforeEach(() => {
  mockFetch.mockReset();
  mockFetch.mockImplementation((_, init) => {
    const body = JSON.parse((init as RequestInit).body as string);
    if (body.query.includes("recipeNutrition")) {
      return Promise.resolve(
        gql({
          recipeNutrition: {
            entries: [{ name: "Calories", unit: "kcal", amount: 320 }],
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
    if (body.query.includes("recipe(")) {
      return Promise.resolve(gql({ recipe }));
    }
    if (body.query.includes("recipes(")) {
      return Promise.resolve(
        gql({
          recipes: {
            items: [recipe],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        })
      );
    }
    return Promise.resolve(gql({}));
  });
});

describe("RecipeAutocomplete", () => {
  it("opens the shared recipe card from a picker option without selecting it", async () => {
    const onChange = jest.fn();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <RecipeAutocomplete value={null} onChange={onChange} />
      </QueryClientProvider>
    );

    fireEvent.change(screen.getByLabelText("Recipe"), { target: { value: "chi" } });
    const preview = await screen.findByRole(
      "button",
      { name: "Open Chili recipe card" },
      { timeout: 2000 }
    );
    // mousedown must be default-prevented: otherwise focus leaves the input,
    // the listbox unmounts mid-click, and the card never opens.
    expect(fireEvent.mouseDown(preview)).toBe(false);
    fireEvent.click(preview);

    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Nutrition per serving")).toBeInTheDocument();
    expect(within(dialog).getByText("320 kcal")).toBeInTheDocument();
    expect(onChange).not.toHaveBeenCalled();
  });
});
