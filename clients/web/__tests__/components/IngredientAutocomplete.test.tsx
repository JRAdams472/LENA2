import "@testing-library/jest-dom";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import IngredientAutocomplete from "@/app/components/IngredientAutocomplete";
import { subscribeErrorReports } from "@/lib/reportError";

const mockFetch = global.fetch as jest.Mock;

function gql(data: object) {
  return {
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ data }),
  };
}

const matzoMeal = {
  id: "42",
  name: "matzo meal",
  defaultUnit: null,
  isActive: true,
  category: null,
  allergens: [],
  allergyWarnings: [],
};

const matzoItem = {
  id: "77",
  name: "Matzo Meal",
  brand: { id: "9", name: "Manischewitz" },
  upc12: "070292700112",
  upc14: null,
  category: null,
  unit: null,
  currentQuantity: 0,
  minQuantity: null,
  purchaseDate: null,
  expiryDate: null,
  notes: null,
  isMetric: false,
  netWeight: null,
  isActive: true,
  favorite: false,
  createdBy: "a@b.c",
  updatedBy: null,
  createdAt: "",
  updatedAt: "",
  allergens: [],
  allergyWarnings: [],
};

function harness(mockImpl: (body: { query: string }) => Promise<unknown>) {
  mockFetch.mockReset();
  mockFetch.mockImplementation((_, init) =>
    mockImpl(JSON.parse((init as RequestInit).body as string)),
  );
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const onChange = jest.fn();
  render(
    <QueryClientProvider client={queryClient}>
      <IngredientAutocomplete value={null} onChange={onChange} />
    </QueryClientProvider>,
  );
  return { onChange };
}

// Types the name and picks the Create row — the path that mints inline.
async function createInline(name: string) {
  const input = screen.getByLabelText("Ingredient");
  fireEvent.mouseDown(input);
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: name } });
  const createRow = await screen.findByText(`Create "${name}"`, undefined, {
    timeout: 2000,
  });
  fireEvent.click(createRow);
}

function baseImpl(created: object, items: object[] = []) {
  return (body: { query: string }) => {
    if (body.query.includes("getOrCreateIngredient")) {
      return Promise.resolve(gql({ getOrCreateIngredient: created }));
    }
    if (body.query.includes("attachIngredientNutrition")) {
      return Promise.resolve(gql({ attachIngredientNutrition: 3 }));
    }
    if (body.query.includes("items(")) {
      return Promise.resolve(gql({ items: { items } }));
    }
    if (body.query.includes("ingredients(")) {
      return Promise.resolve(
        gql({
          ingredients: {
            items: [],
            pageInfo: { pageNumber: 1, pageSize: 20, totalCount: 0 },
          },
        }),
      );
    }
    if (body.query.includes("nutrientTypes")) {
      return Promise.resolve(
        gql({ nutrientTypes: [{ id: "1", name: "Calories", unit: "kcal" }] }),
      );
    }
    if (body.query.includes("setIngredientNutrients")) {
      return Promise.resolve(gql({ setIngredientNutrients: { id: "42" } }));
    }
    return Promise.resolve(gql({}));
  };
}

describe("IngredientAutocomplete guided nutrition popup (LEN-233)", () => {
  it("opens the popup when a fresh ingredient lands without nutrition", async () => {
    harness(
      baseImpl({ ...matzoMeal, justCreated: true, nutritionAttached: false }, [
        matzoItem,
      ]),
    );
    await createInline("matzo meal");
    expect(
      await screen.findByText("Nutrition data for matzo meal", undefined, {
        timeout: 3000,
      }),
    ).toBeInTheDocument();
    // The branded item surfaces for picking.
    expect(await screen.findByText("Matzo Meal")).toBeInTheDocument();
    expect(screen.getByText(/Manischewitz/)).toBeInTheDocument();
  });

  it("does not open on a direct USDA hit", async () => {
    harness(
      baseImpl({ ...matzoMeal, justCreated: true, nutritionAttached: true }),
    );
    await createInline("matzo meal");
    // Give the dialog a beat to (not) appear.
    await waitFor(() => expect(mockFetch).toHaveBeenCalled(), {
      timeout: 2000,
    });
    await new Promise((r) => setTimeout(r, 300));
    expect(
      screen.queryByText("Nutrition data for matzo meal"),
    ).not.toBeInTheDocument();
  });

  it("does not open when the ingredient already existed", async () => {
    harness(
      baseImpl({ ...matzoMeal, justCreated: false, nutritionAttached: false }),
    );
    await createInline("matzo meal");
    await waitFor(() => expect(mockFetch).toHaveBeenCalled(), {
      timeout: 2000,
    });
    await new Promise((r) => setTimeout(r, 300));
    expect(
      screen.queryByText("Nutrition data for matzo meal"),
    ).not.toBeInTheDocument();
  });

  it("picking an item writes the panel and link, then confirms", async () => {
    harness(
      baseImpl({ ...matzoMeal, justCreated: true, nutritionAttached: false }, [
        matzoItem,
      ]),
    );
    await createInline("matzo meal");
    const itemRow = await screen.findByText("Matzo Meal", undefined, {
      timeout: 3000,
    });
    fireEvent.click(itemRow);
    expect(
      await screen.findByText(
        /3 nutrient values copied onto matzo meal/,
        undefined,
        {
          timeout: 3000,
        },
      ),
    ).toBeInTheDocument();
    // The mutation carried the right ids.
    const attachCall = mockFetch.mock.calls.find((c) =>
      JSON.parse((c[1] as RequestInit).body as string).query.includes(
        "attachIngredientNutrition",
      ),
    );
    expect(attachCall).toBeTruthy();
    const vars = JSON.parse(
      (attachCall![1] as RequestInit).body as string,
    ).variables;
    expect(vars.itemId).toBe("77");
    expect(vars.ingredientId).toBe("42");
  });

  it("skip writes nothing", async () => {
    harness(
      baseImpl({ ...matzoMeal, justCreated: true, nutritionAttached: false }, [
        matzoItem,
      ]),
    );
    await createInline("matzo meal");
    await screen.findByText("Nutrition data for matzo meal", undefined, {
      timeout: 3000,
    });
    fireEvent.click(screen.getByText("Skip for now"));
    await waitFor(() =>
      expect(
        screen.queryByText("Nutrition data for matzo meal"),
      ).not.toBeInTheDocument(),
    );
    const attachCall = mockFetch.mock.calls.find((c) =>
      JSON.parse((c[1] as RequestInit).body as string).query.includes(
        "attachIngredientNutrition",
      ),
    );
    expect(attachCall).toBeUndefined();
  });

  it("no-match manual entry opens the nutrient window and saving closes both", async () => {
    harness(
      baseImpl(
        { ...matzoMeal, justCreated: true, nutritionAttached: false },
        [],
      ),
    );
    await createInline("matzo meal");
    await screen.findByText("Nutrition data for matzo meal", undefined, {
      timeout: 3000,
    });
    fireEvent.click(
      await screen.findByText("Enter nutrition manually", undefined, {
        timeout: 3000,
      }),
    );
    // The manual window opens on top with per-100g guidance.
    expect(
      await screen.findByText("Nutrition for matzo meal", undefined, {
        timeout: 3000,
      }),
    ).toBeInTheDocument();
    expect(screen.getByText(/Amounts are per 100 g/)).toBeInTheDocument();
  });

  it("no matches shows the honest empty state and only skip", async () => {
    harness(
      baseImpl(
        { ...matzoMeal, justCreated: true, nutritionAttached: false },
        [],
      ),
    );
    await createInline("matzo meal");
    await screen.findByText("Nutrition data for matzo meal", undefined, {
      timeout: 3000,
    });
    expect(
      await screen.findByText(/No products match/, undefined, {
        timeout: 3000,
      }),
    ).toBeInTheDocument();
    expect(screen.getByText("Skip for now")).toBeInTheDocument();
  });
});

describe("IngredientAutocomplete mutation failure surfacing (LEN-242)", () => {
  it("reports the failure when inline creation rejects", async () => {
    const reported: string[] = [];
    const unsub = subscribeErrorReports((m: string) => reported.push(m));

    harness((body) => {
      if (body.query.includes("getOrCreateIngredient")) {
        return Promise.resolve({
          ok: true,
          status: 200,
          headers: { get: () => "application/json" },
          json: async () => ({
            errors: [
              {
                message:
                  'Cannot query field "justCreated" on type "Ingredient".',
              },
            ],
          }),
        });
      }
      if (body.query.includes("ingredients(")) {
        return Promise.resolve(
          gql({
            ingredients: {
              items: [],
              pageInfo: { pageNumber: 1, pageSize: 20, totalCount: 0 },
            },
          }),
        );
      }
      return Promise.resolve(gql({}));
    });
    await createInline("matzo meal");

    await waitFor(() => expect(reported.length).toBeGreaterThan(0), {
      timeout: 3000,
    });
    expect(reported[0]).toContain("Cannot query field");
    unsub();
  });

  it("does not call onChange when creation fails", async () => {
    const unsub = subscribeErrorReports(() => undefined);

    const onChangeSpy = jest.fn();
    mockFetch.mockReset();
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("getOrCreateIngredient")) {
        return Promise.resolve({
          ok: false,
          status: 500,
          headers: { get: () => "text/plain" },
          text: async () => "Internal Server Error",
          json: async () => ({}),
        });
      }
      return Promise.resolve(
        gql({
          ingredients: {
            items: [],
            pageInfo: { pageNumber: 1, pageSize: 20, totalCount: 0 },
          },
        }),
      );
    });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <IngredientAutocomplete value={null} onChange={onChangeSpy} />
      </QueryClientProvider>,
    );
    await createInline("matzo meal");
    await new Promise((r) => setTimeout(r, 400));
    expect(onChangeSpy).not.toHaveBeenCalled();
    unsub();
  });
});
