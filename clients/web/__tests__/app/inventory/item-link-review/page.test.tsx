import "@testing-library/jest-dom";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import ItemLinkReviewPage from "@/app/member/inventory/item-link-review/page";

jest.mock("../../../../app/auth/useMe");
import { useMe } from "@/app/auth/useMe";

const mockFetch = global.fetch as jest.Mock;
const mockedUseMe = useMe as jest.Mock;

beforeEach(() => {
  mockedUseMe.mockReturnValue({
    me: { role: "admin" },
    isAdmin: true,
    isLoading: false,
  });
});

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
      <ItemLinkReviewPage />
    </QueryClientProvider>
  );
}

const queueRow = {
  itemId: 101,
  itemName: "Jazmine Rice 5 lb",
  brandName: "Riceland",
  reason: "ambiguous_candidates",
  createdAt: "2026-12-14T00:00:00Z",
  candidates: [
    { ingredientId: 11, name: "rice" },
    { ingredientId: 12, name: "brown rice" },
  ],
};

const noCandidateRow = {
  itemId: 102,
  itemName: "Chocolate Sandwich Cookies",
  brandName: "",
  reason: "weak_evidence",
  createdAt: "2026-12-14T00:00:00Z",
  candidates: [],
};

// Raw GraphQL shape — the api client maps `id` to ingredientID.
const ingredient = {
  id: "42",
  name: "jasmine rice",
  category: null,
  defaultUnit: null,
  isActive: true,
  allergens: [],
  allergyWarnings: [],
};

function dispatch(rows: object[], opts: { ingredients?: object[] } = {}) {
  mockFetch.mockImplementation((_url: string, init: RequestInit) => {
    const body = JSON.parse(init.body as string);
    const q: string = body.query;
    if (q.includes("itemLinkReviews"))
      return Promise.resolve(gql({ itemLinkReviews: rows }));
    if (q.includes("resolveItemLinkReview"))
      return Promise.resolve(gql({ resolveItemLinkReview: true }));
    if (q.includes("ingredients"))
      return Promise.resolve(
        gql({
          ingredients: {
            items: opts.ingredients ?? [],
            pageInfo: { pageNumber: 1, pageSize: 15, totalCount: (opts.ingredients ?? []).length },
          },
        })
      );
    return Promise.reject(new Error(`unexpected query: ${q.slice(0, 80)}`));
  });
}

describe("ItemLinkReviewPage", () => {
  beforeEach(() => mockFetch.mockReset());

  it("lists queued rows with candidates, reasons, and actions", async () => {
    dispatch([queueRow, noCandidateRow]);
    renderPage();

    expect(await screen.findByText("Jazmine Rice 5 lb")).toBeInTheDocument();
    expect(screen.getByText("Riceland")).toBeInTheDocument();
    expect(screen.getByText("Ambiguous candidates")).toBeInTheDocument();
    expect(screen.getByText("Weak evidence")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Accept rice" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Accept brown rice" })).toBeInTheDocument();
    expect(screen.getByText("no candidates")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Dismiss" }).length).toBe(2);
  });

  it("accepting a candidate resolves with that ingredient id", async () => {
    dispatch([queueRow]);
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Accept rice" }));

    await waitFor(() =>
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("resolveItemLinkReview") &&
            b.variables.itemId === "101" &&
            b.variables.ingredientId === "11"
        )
      ).toBe(true)
    );
    expect(await screen.findByText("Link written with admin provenance.")).toBeInTheDocument();
  });

  it("dismissing resolves with a null ingredient id", async () => {
    dispatch([queueRow]);
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Dismiss" }));

    await waitFor(() =>
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("resolveItemLinkReview") &&
            b.variables.itemId === "101" &&
            b.variables.ingredientId === null
        )
      ).toBe(true)
    );
    expect(await screen.findByText("Row dismissed as not-linkable.")).toBeInTheDocument();
  });

  it("correct flow opens the popover, searches ingredients, and writes the picked link", async () => {
    dispatch([queueRow], { ingredients: [ingredient] });
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Correct…" }));
    expect(await screen.findByText("Correct link for Jazmine Rice 5 lb")).toBeInTheDocument();

    const input = screen.getByLabelText("Ingredient");
    fireEvent.change(input, { target: { value: "jasmine" } });

    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("ingredients") && b.variables.search === "jasmine")
      ).toBe(true)
    );

    // Write link stays disabled until an option is picked.
    expect(screen.getByRole("button", { name: "Write link" })).toBeDisabled();

    const option = await screen.findByText("jasmine rice");
    fireEvent.click(option);
    fireEvent.click(screen.getByRole("button", { name: "Write link" }));

    await waitFor(() =>
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("resolveItemLinkReview") &&
            b.variables.itemId === "101" &&
            b.variables.ingredientId === "42"
        )
      ).toBe(true)
    );
  });

  it("shows the empty-queue message when nothing is pending", async () => {
    dispatch([]);
    renderPage();

    expect(await screen.findByText(/The queue is empty/)).toBeInTheDocument();
  });

  it("surfaces query errors", async () => {
    mockFetch.mockImplementation((_url: string, init: RequestInit) => {
      const body = JSON.parse(init.body as string);
      if (body.query.includes("itemLinkReviews")) {
        return Promise.resolve({
          ok: true,
          status: 200,
          headers: { get: () => "application/json" },
          json: async () => ({ errors: [{ message: "boom" }] }),
        });
      }
      return Promise.reject(new Error("unexpected"));
    });
    renderPage();

    expect(await screen.findByText("boom")).toBeInTheDocument();
  });
});
