import "@testing-library/jest-dom";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import ItemsPage from "@/app/member/inventory/items/page";

jest.mock("../../../../app/auth/useMe");
import { useMe } from "../../../../app/auth/useMe";

const mockedUseMe = useMe as jest.Mock;

const mockFetch = global.fetch as jest.Mock;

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

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <ItemsPage />
    </QueryClientProvider>
  );
}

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
  minQty: 1,
  purchaseAt: null,
  expiresAt: null,
  notes: null,
  isFavorite: false,
  item: { id: "1" },
};

describe("items page", () => {
  beforeEach(() => {
    mockFetch.mockReset();
    jest.spyOn(window, "confirm").mockReturnValue(true);
    mockedUseMe.mockReturnValue({
      me: { userID: 1, role: "admin" },
      isAdmin: true,
      isLoading: false,
      error: null,
      refetch: jest.fn(),
    });

    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("createItem")) {
        return Promise.resolve(
          gql({
            createItem: {
              ...item,
              id: "2",
              name: "Butter",
              brand: { id: "2", name: "DairyCo" },
              category: { id: "3", name: "Dairy", description: null },
            },
          })
        );
      }
      if (body.query.includes("updateItem")) {
        return Promise.resolve(gql({ updateItem: { ...item, name: "Whole Milk" } }));
      }
      if (body.query.includes("deleteItem")) {
        return Promise.resolve(gql({ deleteItem: true }));
      }
      if (body.query.includes("adjustUserItem")) {
        return Promise.resolve(gql({ adjustUserItem: { id: "10" } }));
      }
      if (body.query.includes("setItemFavorite")) {
        return Promise.resolve(gql({ setItemFavorite: true }));
      }
      if (body.query.includes("itemNutrition")) {
        return Promise.resolve(
          gql({
            itemNutrition: {
              entries: [
                { name: "Calories", unit: "kcal", amount: 61 },
                { name: "Protein", unit: "g", amount: 3.2 },
                { name: "Vitamin D", unit: "µg", amount: 1.2 },
              ],
              sourceIngredient: null,
            },
          })
        );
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
      if (body.query.includes("frequentBrands")) {
        return Promise.resolve(
          gql({
            frequentBrands: [{ id: "2", name: "DairyCo" }],
          })
        );
      }
      if (body.query.includes("categories")) {
        return Promise.resolve(
          gql({
            categories: [
              {
                id: "3",
                name: "Dairy",
                description: null,
                isActive: true,
                isProtein: false,
              },
            ],
          })
        );
      }
      return Promise.resolve(
        gql({
          searchBrands: [{ id: "2", name: "DairyCo" }],
          items: {
            items: [item],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        })
      );
    });
  });

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("lists items", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("Milk")).toBeInTheDocument());
    expect(screen.getByText("DairyCo")).toBeInTheDocument();
    const bodies = getBodies();
    expect(bodies.some((b) => b.query.includes("items"))).toBe(true);
    expect(bodies.some((b) => b.query.includes("userItems"))).toBe(true);
    expect(bodies.some((b) => b.query.includes("frequentBrands"))).toBe(true);
  });

  it("opens the per-item nutrition popup in label form", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));

    fireEvent.click(screen.getByRole("button", { name: "Nutrition for Milk" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Milk")).toBeInTheDocument();
    expect(await within(dialog).findByText("Nutrition per 100 g")).toBeInTheDocument();
    expect(within(dialog).getByText("61 kcal")).toBeInTheDocument();
    expect(within(dialog).getByText("Protein")).toBeInTheDocument();
    // A direct panel is not an aggregation — no coverage language.
    expect(within(dialog).queryByText(/Complete ingredient coverage/)).not.toBeInTheDocument();
    // The query goes out lazily for the clicked row.
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("itemNutrition") && b.variables.itemId === "1")
      ).toBe(true)
    );
  });

  it("reports ingredient provenance when the panel comes from the ingredient", async () => {
    const baseImpl = mockFetch.getMockImplementation();
    mockFetch.mockImplementation((input, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("itemNutrition")) {
        return Promise.resolve(
          gql({
            itemNutrition: {
              entries: [{ name: "Calories", unit: "kcal", amount: 143 }],
              sourceIngredient: "eggs",
            },
          })
        );
      }
      return baseImpl?.(input, init);
    });
    renderPage();
    await waitFor(() => screen.getByText("Milk"));

    fireEvent.click(screen.getByRole("button", { name: "Nutrition for Milk" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      await within(dialog).findByText(/Panel from the eggs ingredient/)
    ).toBeInTheDocument();
    // The brand survives alongside the provenance note.
    expect(within(dialog).getByText(/DairyCo/)).toBeInTheDocument();
  });

  it("renders the honest empty state for items without nutrient rows", async () => {
    const baseImpl = mockFetch.getMockImplementation();
    mockFetch.mockImplementation((input, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("itemNutrition")) {
        return Promise.resolve(
          gql({ itemNutrition: { entries: [], sourceIngredient: null } })
        );
      }
      return baseImpl?.(input, init);
    });
    renderPage();
    await waitFor(() => screen.getByText("Milk"));

    fireEvent.click(screen.getByRole("button", { name: "Nutrition for Milk" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("No nutrition data yet")).toBeInTheDocument();
  });

  it("creates an item", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Butter" } });
    // Category lives inside the collapsed "Catalog details" section.
    fireEvent.click(await screen.findByText(/Catalog details/));
    fireEvent.mouseDown(
      await screen.findByRole("combobox", { name: "Category" })
    );
    fireEvent.click(await screen.findByRole("option", { name: "Dairy" }));
    fireEvent.change(screen.getByLabelText("Unit"), { target: { value: "lb" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const call = getBodies().find((b) => b.query.includes("createItem"));
      expect(call?.variables.input.categoryId).toBe("3");
      expect(call?.variables.input.name).toBe("Butter");
    });
  });

  it("edits an item", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    const row = screen.getByText("Milk").closest("tr")!;
    fireEvent.click(
      row.querySelector('[data-testid="row-edit-button"]')!
    );
    const nameInput = await screen.findByLabelText("Name");
    expect(nameInput).toHaveValue("Milk");
    fireEvent.change(nameInput, { target: { value: "Whole Milk" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("updateItem") && b.variables.id === "1")).toBe(true);
    });
  });

  it("deletes an item after confirming", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    const row = screen.getByText("Milk").closest("tr")!;
    fireEvent.click(
      row.querySelector('[data-testid="row-delete-button"]')!
    );
    // Deletion goes through the styled confirm dialog first.
    expect(
      getBodies().some((b) => b.query.includes("deleteItem"))
    ).toBe(false);
    const confirm = await screen.findByRole("dialog", { name: "Delete item" });
    expect(confirm).toHaveTextContent('Delete "Milk"?');
    fireEvent.click(within(confirm).getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(getBodies().some((b) => b.query.includes("deleteItem") && b.variables.id === "1")).toBe(true);
    });
  });

  it("adds to inventory via the quantity dialog", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    const row = screen.getByText("Milk").closest("tr")!;
    fireEvent.click(
      within(row).getByRole("button", { name: "Add to Inventory" })
    );

    const input = await screen.findByLabelText("How many to add");
    expect(input).toHaveValue("1");

    fireEvent.click(screen.getByRole("button", { name: "Increase quantity" }));
    fireEvent.click(screen.getByRole("button", { name: "Increase quantity" }));
    expect(input).toHaveValue("3");

    fireEvent.change(input, { target: { value: "a4b" } });
    expect(input).toHaveValue("4");

    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("adjustUserItem") &&
            b.variables.itemId === "1" &&
            b.variables.quantity === 9
        )
      ).toBe(true);
    });
  });

  it("edits quantity via the column link", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    const row = screen.getByText("Milk").closest("tr")!;
    fireEvent.click(within(row).getByRole("button", { name: "5 gallon" }));

    const input = await screen.findByLabelText("Quantity");
    expect(input).toHaveValue("5");

    fireEvent.change(input, { target: { value: "12" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("adjustUserItem") &&
            b.variables.itemId === "1" &&
            b.variables.quantity === 12
        )
      ).toBe(true);
    });
  });

  it("toggles favorite instantly via the column star", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    const row = screen.getByText("Milk").closest("tr")!;
    // One interaction — the star toggles in place, no dialog.
    fireEvent.click(within(row).getByRole("button", { name: "Add to favorites" }));
    await waitFor(() => {
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("setItemFavorite") &&
            b.variables.itemId === "1" &&
            b.variables.isFavorite === true
        )
      ).toBe(true);
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("renders purchase and expiry as date pickers", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Purchase Date")).toHaveAttribute(
      "type",
      "date"
    );
    expect(within(dialog).getByLabelText("Expiry Date")).toHaveAttribute(
      "type",
      "date"
    );
  });

  it("collapses catalog fields and explains the barcode formats", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    const dialog = await screen.findByRole("dialog");

    // Collapsed by default — catalog pickers aren't exposed until expanded.
    expect(
      within(dialog).queryByRole("combobox", { name: "Category" })
    ).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByText(/Catalog details/));

    expect(
      await within(dialog).findByRole("combobox", { name: "Category" })
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText("12-digit barcode (US products)")
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText("14-digit barcode (international / case packs)")
    ).toBeInTheDocument();
  });

  it("saves barcode fields through the dialog", async () => {
    renderPage();
    await waitFor(() => screen.getByText("Milk"));
    fireEvent.click(screen.getByRole("button", { name: /create/i }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Name"), {
      target: { value: "Butter" },
    });
    fireEvent.click(within(dialog).getByText(/Catalog details/));
    fireEvent.change(await within(dialog).findByLabelText("UPC-A"), {
      target: { value: "012345678905" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const call = getBodies().find((b) => b.query.includes("createItem"));
      expect(call?.variables.input.upc12).toBe("012345678905");
      expect(call?.variables.input.upc14).toBeNull();
    });
  });
});
