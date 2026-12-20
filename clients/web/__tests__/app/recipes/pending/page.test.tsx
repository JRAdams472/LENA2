import "@testing-library/jest-dom";
import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import PendingRecipesPage from "@/app/member/recipes/pending/page";

jest.mock("../../../../app/auth/useMe");
import { useMe } from "../../../../app/auth/useMe";

const mockedUseMe = useMe as jest.Mock;

const mockFetch = global.fetch as jest.Mock;

jest.mock("next/navigation", () => ({
  useRouter: jest.fn(() => ({ push: jest.fn() })),
  useParams: jest.fn(() => ({})),
  usePathname: jest.fn(() => "/member/recipes/pending"),
}));

function gql(data: object) {
  return {
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ data }),
  };
}

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <PendingRecipesPage />
    </QueryClientProvider>
  );
}

const recipeImport = {
  id: "1",
  sourceFilename: "recipe-scan.png",
  status: "ready",
  ocrText: null,
  draft: null,
  review: null,
  recipe: null,
  profanityFlag: false,
  profanityReason: null,
  errorMessage: null,
};

function meReturn(isAdmin: boolean, isLoading = false) {
  return {
    me: isAdmin ? { userID: 1, role: "admin" } : { userID: 2, role: "member" },
    isAdmin,
    isLoading,
    error: null,
    refetch: jest.fn(),
  };
}

beforeEach(() => {
  mockFetch.mockReset();
});

describe("pending recipes page", () => {
  it("shows Forbidden for non-admins", () => {
    mockedUseMe.mockReturnValue(meReturn(false));
    renderPage();
    expect(screen.getByText(/Forbidden/i)).toBeInTheDocument();
  });

  it("lists pending recipe imports for admins", async () => {
    mockedUseMe.mockReturnValue(meReturn(true));
    mockFetch.mockImplementation(() =>
      Promise.resolve(
        gql({
          pendingRecipeImports: {
            items: [recipeImport],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
          },
        })
      )
    );
    renderPage();
    await waitFor(() =>
      expect(screen.getByText("recipe-scan.png")).toBeInTheDocument()
    );
    expect(screen.getByText("Ready")).toBeInTheDocument();
    const row = screen.getByText("recipe-scan.png").closest("tr")!;
    expect(within(row).getByRole("link", { name: /review/i })).toBeInTheDocument();
  });

  it("renders different status chips", async () => {
    mockedUseMe.mockReturnValue(meReturn(true));
    mockFetch.mockImplementation(() =>
      Promise.resolve(
        gql({
          pendingRecipeImports: {
            items: [
              { ...recipeImport, id: "2", status: "reviewing" },
              { ...recipeImport, id: "3", status: "profanity" },
              { ...recipeImport, id: "4", status: "failed" },
              { ...recipeImport, id: "5", status: "ocred" },
              { ...recipeImport, id: "6", status: "unknown" },
            ],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 5 },
          },
        })
      )
    );
    renderPage();
    await waitFor(() =>
      expect(screen.getByText("Reviewing")).toBeInTheDocument()
    );
    expect(screen.getByText("Profanity")).toBeInTheDocument();
    expect(screen.getByText("Failed")).toBeInTheDocument();
    expect(screen.getByText("Processing")).toBeInTheDocument();
    expect(screen.getByText("unknown")).toBeInTheDocument();
  });

  it("shows a loading spinner while useMe is loading", () => {
    mockedUseMe.mockReturnValue(meReturn(false, true));
    renderPage();
    expect(screen.getByRole("progressbar")).toBeInTheDocument();
  });

  it("lists member submissions with review links to the recipe page", async () => {
    mockedUseMe.mockReturnValue(meReturn(true));
    mockFetch.mockImplementation((_, init) => {
      const body = JSON.parse((init as RequestInit).body as string);
      if (body.query.includes("pendingRecipes")) {
        return Promise.resolve(
          gql({
            pendingRecipes: {
              items: [
                {
                  id: "42",
                  name: "Grandma Soup",
                  description: null,
                  servings: 4,
                  prepTimeMinutes: null,
                  cookTimeMinutes: null,
                  isFavorite: false,
                  selectionCount: 0,
                  personalSelectionCount: 0,
                  myRating: null,
                  averageRating: null,
                  ratingCount: 0,
                  householdId: "9",
                  status: "pending",
                  submittedByMe: false,
                  rejectionReason: null,
                  submittedAt: "2026-12-19T10:00:00Z",
                  items: [],
                  steps: [],
                  categories: [],
                  householdDelta: null,
                },
              ],
              pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 1 },
            },
          })
        );
      }
      return Promise.resolve(
        gql({
          pendingRecipeImports: {
            items: [],
            pageInfo: { pageNumber: 1, pageSize: 25, totalCount: 0 },
          },
        })
      );
    });
    renderPage();
    await waitFor(() =>
      expect(screen.getByText("Grandma Soup")).toBeInTheDocument()
    );
    const row = screen.getByText("Grandma Soup").closest("tr")!;
    const link = within(row).getByRole("link", { name: /review/i });
    expect(link).toHaveAttribute("href", "/member/recipes/42");
  });
  it("shows an error if the list fails to load", async () => {
    mockedUseMe.mockReturnValue(meReturn(true));
    mockFetch.mockRejectedValue(new Error("Network down"));
    renderPage();
    await waitFor(() =>
      expect(screen.getAllByText(/Network down/i).length).toBeGreaterThan(0)
    );
  });
});
