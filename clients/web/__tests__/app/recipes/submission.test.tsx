import "@testing-library/jest-dom";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import RecipeDetailPage from "@/app/member/recipes/[id]/page";

jest.mock("../../../app/auth/useMe");
import { useMe } from "../../../app/auth/useMe";

const mockedUseMe = useMe as jest.Mock;
const mockFetch = global.fetch as jest.Mock;

jest.mock("next/navigation", () => ({
  useRouter: jest.fn(() => ({ push: jest.fn() })),
  useParams: jest.fn(() => ({ id: "1" })),
  usePathname: jest.fn(() => "/member/recipes/1"),
}));

jest.mock("../../../lib/ai/engineStore", () => ({
  useLocalEngineReady: () => false,
}));
jest.mock("../../../lib/ai/suggest", () => ({ suggestPairings: jest.fn() }));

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
      <RecipeDetailPage />
    </QueryClientProvider>
  );
}

function recipeWith(status: string, extra?: object) {
  return {
    id: "1",
    name: "Family Pie",
    description: "Household recipe",
    servings: 4,
    prepTimeMinutes: 10,
    cookTimeMinutes: 20,
    isFavorite: false,
    selectionCount: 0,
    personalSelectionCount: 0,
    myRating: null,
    averageRating: null,
    ratingCount: 0,
    categories: [],
    items: [],
    steps: [],
    householdDelta: null,
    householdId: "9",
    status,
    submittedByMe: true,
    rejectionReason: null,
    submittedAt: null,
    ...extra,
  };
}

const member = {
  me: { role: "member", household: { householdID: 9 } },
  isAdmin: false,
  isLoading: false,
};

const admin = {
  me: { role: "admin", household: { householdID: 2 } },
  isAdmin: true,
  isLoading: false,
};

function mockApi(recipe: object) {
  mockFetch.mockImplementation((_, init) => {
    const body = JSON.parse((init as RequestInit).body as string);
    if (body.query.includes("submitRecipeForApproval")) {
      return Promise.resolve(
        gql({ submitRecipeForApproval: { ...recipe, status: "pending" } })
      );
    }
    if (body.query.includes("rescindRecipeSubmission")) {
      return Promise.resolve(
        gql({ rescindRecipeSubmission: { ...recipe, status: "private" } })
      );
    }
    if (body.query.includes("approveRecipe")) {
      return Promise.resolve(
        gql({ approveRecipe: { ...recipe, status: "approved" } })
      );
    }
    if (body.query.includes("rejectRecipe")) {
      return Promise.resolve(
        gql({ rejectRecipe: { ...recipe, status: "rejected" } })
      );
    }
    if (body.query.includes("recordView")) {
      return Promise.resolve(gql({ recordView: true }));
    }
    if (body.query.includes("units")) {
      return Promise.resolve(gql({ units: [] }));
    }
    if (body.query.includes("aiAvailable")) {
      return Promise.resolve(gql({ aiAvailable: false }));
    }
    return Promise.resolve(gql({ recipe }));
  });
}

beforeEach(() => {
  mockFetch.mockReset();
});

afterEach(() => {
  jest.restoreAllMocks();
});

describe("recipe detail — submission lifecycle (LEN-256)", () => {
  it("owners of a private recipe see the submit button and clicking it fires the mutation", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(recipeWith("private"));
    renderPage();
    const btn = await screen.findByRole("button", {
      name: "Submit for public review",
    });
    fireEvent.click(btn);
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("submitRecipeForApproval"))
      ).toBe(true)
    );
    // No admin decision buttons for members.
    expect(
      screen.queryByRole("button", { name: "Approve to public catalog" })
    ).not.toBeInTheDocument();
  });

  it("pending recipes explain the edit-lock and offer rescind to the submitter", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(recipeWith("pending"));
    renderPage();
    await waitFor(() =>
      expect(screen.getByText(/Awaiting admin review/)).toBeInTheDocument()
    );
    const btn = screen.getByRole("button", { name: "Rescind submission" });
    fireEvent.click(btn);
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("rescindRecipeSubmission"))
      ).toBe(true)
    );
    // Pending recipes are edit-locked — no submit button while under review.
    expect(
      screen.queryByRole("button", { name: "Submit for public review" })
    ).not.toBeInTheDocument();
  });

  it("rejected recipes show the admin's reason and allow resubmission", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(
      recipeWith("rejected", { rejectionReason: "Needs real measurements" })
    );
    renderPage();
    await waitFor(() =>
      expect(
        screen.getByText(/Needs real measurements/)
      ).toBeInTheDocument()
    );
    expect(
      screen.getByRole("button", { name: "Submit for public review" })
    ).toBeInTheDocument();
  });

  it("admins reviewing a pending recipe can approve it in place", async () => {
    mockedUseMe.mockReturnValue(admin);
    mockApi(recipeWith("pending"));
    renderPage();
    const btn = await screen.findByRole("button", {
      name: "Approve to public catalog",
    });
    fireEvent.click(btn);
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("approveRecipe"))
      ).toBe(true)
    );
  });

  it("admin rejection requires a reason and sends it with the mutation", async () => {
    mockedUseMe.mockReturnValue(admin);
    mockApi(recipeWith("pending"));
    renderPage();
    const rejectBtn = await screen.findByRole("button", { name: "Reject" });
    fireEvent.click(rejectBtn);
    // Confirm is disabled until a reason is written.
    const confirm = screen.getByRole("button", { name: "Confirm rejection" });
    expect(confirm).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Rejection reason"), {
      target: { value: "Incomplete ingredient list" },
    });
    expect(confirm).toBeEnabled();
    fireEvent.click(confirm);
    await waitFor(() => {
      const rejection = getBodies().find((b) =>
        b.query.includes("rejectRecipe")
      );
      expect(rejection).toBeTruthy();
      expect(rejection.variables.reason).toBe("Incomplete ingredient list");
    });
  });

  it("admins do not see the member submit flow on public recipes", async () => {
    mockedUseMe.mockReturnValue(admin);
    mockApi(recipeWith("approved", { householdId: null }));
    renderPage();
    await waitFor(() =>
      expect(screen.getByText("Family Pie")).toBeInTheDocument()
    );
    expect(
      screen.queryByRole("button", { name: "Submit for public review" })
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Approve to public catalog" })
    ).not.toBeInTheDocument();
  });
});
