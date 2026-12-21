import "@testing-library/jest-dom";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import RecipeDetailPage from "@/app/member/recipes/[id]/page";
import { diffProposal } from "@/app/member/recipes/[id]/ProposalReviewSection";
import type { Recipe, RecipeEditProposal } from "@/lib/types";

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

// A public canonical recipe — null householdId — with one item and two
// steps so the proposal diff has something to chew on.
function publicRecipe(extra?: object) {
  return {
    id: "1",
    name: "Public Pie",
    description: null,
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
    items: [
      {
        id: "11",
        item: null,
        ingredient: { id: "5", name: "Flour" },
        quantity: 2,
        unit: "cup",
        section: null,
        displayOrder: 1,
        notes: null,
        isOptional: false,
        deltaKind: null,
      },
    ],
    steps: [
      {
        id: "21",
        stepNumber: 1,
        instruction: "Mix",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
        deltaKind: null,
      },
    ],
    householdDelta: null,
    householdId: null,
    status: "approved",
    submittedByMe: false,
    rejectionReason: null,
    submittedAt: null,
    ...extra,
  };
}

const delta = {
  id: "7",
  recipeId: "1",
  items: [],
  steps: [],
  stale: false,
  updatedAt: "2026-01-01T00:00:00Z",
};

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

function pendingProposal(extra?: object) {
  return {
    id: "42",
    status: "pending",
    note: "fixed the temp",
    proposedByUserId: "3",
    createdAt: "2026-01-02T00:00:00Z",
    rejectionReason: null,
    name: "Public Pie",
    description: null,
    servings: 4,
    prepTimeMinutes: 10,
    cookTimeMinutes: 20,
    recipe: { id: "1", name: "Public Pie" },
    items: [
      {
        itemId: null,
        ingredientId: "5",
        displayName: "Flour",
        quantity: 2.5,
        unitName: "cup",
        section: null,
        displayOrder: 1,
        notes: null,
        isOptional: false,
      },
    ],
    steps: [
      {
        stepNumber: 1,
        instruction: "Mix thoroughly",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
    ],
    ...extra,
  };
}

function mockApi(recipe: object, opts?: { proposals?: object[] }) {
  mockFetch.mockImplementation((_, init) => {
    const body = JSON.parse((init as RequestInit).body as string);
    if (body.query.includes("proposeRecipeEdit")) {
      return Promise.resolve(gql({ proposeRecipeEdit: pendingProposal() }));
    }
    if (body.query.includes("rescindRecipeEditProposal")) {
      return Promise.resolve(
        gql({ rescindRecipeEditProposal: pendingProposal({ status: "rescinded" }) })
      );
    }
    if (body.query.includes("approveRecipeEditProposal")) {
      return Promise.resolve(
        gql({ approveRecipeEditProposal: pendingProposal({ status: "approved" }) })
      );
    }
    if (body.query.includes("myRecipeEditProposals")) {
      return Promise.resolve(
        gql({ myRecipeEditProposals: opts?.proposals ?? [] })
      );
    }
    if (body.query.includes("recipeEditProposalsForRecipe")) {
      return Promise.resolve(
        gql({ recipeEditProposalsForRecipe: opts?.proposals ?? [] })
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

describe("recipe detail — edit proposals (LEN-258)", () => {
  it("members on public recipes see the propose button; admins do not", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(publicRecipe());
    renderPage();
    expect(
      await screen.findByRole("button", { name: "Propose changes upstream" })
    ).toBeInTheDocument();
  });

  it("admins editing directly never see the propose button", async () => {
    mockedUseMe.mockReturnValue(admin);
    mockApi(publicRecipe());
    renderPage();
    await waitFor(() =>
      expect(screen.getByText("Public Pie")).toBeInTheDocument()
    );
    expect(
      screen.queryByRole("button", { name: "Propose changes upstream" })
    ).not.toBeInTheDocument();
  });

  it("the dialog warns when no tweaks exist and keeps submit disabled", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(publicRecipe());
    renderPage();
    fireEvent.click(
      await screen.findByRole("button", { name: "Propose changes upstream" })
    );
    await screen.findByText(/haven't tweaked this recipe yet/);
    expect(
      screen.getByRole("button", { name: "Submit proposal" })
    ).toBeDisabled();
  });

  it("submitting with tweaks fires proposeRecipeEdit with the note", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(publicRecipe({ householdDelta: delta }));
    renderPage();
    fireEvent.click(
      await screen.findByRole("button", { name: "Propose changes upstream" })
    );
    const note = await screen.findByLabelText("Note for the reviewer");
    fireEvent.change(note, { target: { value: "quantity was wrong" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit proposal" }));
    await waitFor(() =>
      expect(
        getBodies().some(
          (b) =>
            b.query.includes("proposeRecipeEdit") &&
            b.variables.note === "quantity was wrong" &&
            b.variables.recipeId === "1"
        )
      ).toBe(true)
    );
  });

  it("a pending proposal shows the tracking chip and rescind fires", async () => {
    mockedUseMe.mockReturnValue(member);
    mockApi(publicRecipe(), { proposals: [pendingProposal()] });
    renderPage();
    await screen.findByText("Your proposed changes are awaiting admin review");
    expect(
      screen.queryByRole("button", { name: "Propose changes upstream" })
    ).not.toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "Rescind proposal" })
    );
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("rescindRecipeEditProposal"))
      ).toBe(true)
    );
  });

  it("admins see the review diff and approve fires the mutation", async () => {
    mockedUseMe.mockReturnValue(admin);
    mockApi(publicRecipe(), { proposals: [pendingProposal()] });
    renderPage();
    await screen.findByText("Edit proposals awaiting review");
    // Diff lines: quantity change on flour, step text change.
    expect(screen.getByText(/2 cup → 2.5 cup/)).toBeInTheDocument();
    expect(screen.getByText(/Mix" → "Mix thoroughly/)).toBeInTheDocument();
    expect(screen.getByText(/fixed the temp/)).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "Approve — apply to recipe" })
    );
    await waitFor(() =>
      expect(
        getBodies().some((b) => b.query.includes("approveRecipeEditProposal"))
      ).toBe(true)
    );
  });

  it("admins must give a reason to reject", async () => {
    mockedUseMe.mockReturnValue(admin);
    mockApi(publicRecipe(), { proposals: [pendingProposal()] });
    renderPage();
    await screen.findByText("Edit proposals awaiting review");
    fireEvent.click(screen.getByRole("button", { name: "Reject" }));
    const confirm = screen.getByRole("button", { name: "Confirm rejection" });
    expect(confirm).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Rejection reason"), {
      target: { value: "original is correct" },
    });
    expect(confirm).toBeEnabled();
  });
});

describe("diffProposal", () => {
  const canonical = {
    recipeName: "Pie",
    description: null,
    servings: 4,
    recipeItems: [
      {
        itemID: null,
        ingredientID: 5,
        itemName: null,
        ingredientName: "Flour",
        quantity: 2,
        unitOfMeasure: "cup",
        notes: null,
      },
    ],
    recipeSteps: [
      { stepNumber: 1, instruction: "Mix" },
      { stepNumber: 2, instruction: "Bake" },
    ],
  } as unknown as Recipe;

  function proposalWith(items: object[], steps: object[], extra?: object) {
    return {
      name: "Pie",
      description: null,
      servings: 4,
      items: items.map((i) => ({
        itemId: null,
        ingredientId: 5,
        displayName: "Flour",
        unitName: "cup",
        section: null,
        displayOrder: 1,
        notes: null,
        isOptional: false,
        ...i,
      })),
      steps: steps.map((s) => ({
        stepNumber: 1,
        instruction: "Mix",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
        ...s,
      })),
      ...extra,
    } as unknown as RecipeEditProposal;
  }

  it("reports no changes when content matches", () => {
    const diff = diffProposal(
      proposalWith(
        [{ quantity: 2 }],
        [
          { stepNumber: 1, instruction: "Mix" },
          { stepNumber: 2, instruction: "Bake" },
        ]
      ),
      canonical
    );
    expect(diff).toEqual([]);
  });

  it("detects quantity changes, added and removed lines", () => {
    const diff = diffProposal(
      proposalWith(
        [{ quantity: 3 }],
        [
          { stepNumber: 1, instruction: "Mix" },
          { stepNumber: 2, instruction: "Bake" },
        ]
      ),
      canonical
    );
    expect(diff.some((l) => l.kind === "changed" && l.text.includes("2 cup → 3 cup"))).toBe(true);
  });

  it("detects removed canonical lines", () => {
    const diff = diffProposal(
      proposalWith(
        [],
        [
          { stepNumber: 1, instruction: "Mix" },
          { stepNumber: 2, instruction: "Bake" },
        ]
      ),
      canonical
    );
    expect(diff.some((l) => l.kind === "removed" && l.text.includes("Flour"))).toBe(true);
  });

  it("detects step text changes and removals", () => {
    const diff = diffProposal(
      proposalWith(
        [{ quantity: 2 }],
        [{ stepNumber: 1, instruction: "Mix gently" }]
      ),
      canonical
    );
    expect(diff.some((l) => l.text.includes("Mix gently"))).toBe(true);
    expect(diff.some((l) => l.kind === "removed" && l.text.includes("step 2"))).toBe(true);
  });

  it("detects scalar changes", () => {
    const diff = diffProposal(
      proposalWith(
        [{ quantity: 2 }],
        [
          { stepNumber: 1, instruction: "Mix" },
          { stepNumber: 2, instruction: "Bake" },
        ],
        { servings: 6, name: "Better Pie" }
      ),
      canonical
    );
    expect(diff.some((l) => l.text.includes("servings: 4 → 6"))).toBe(true);
    expect(diff.some((l) => l.text.includes("Better Pie"))).toBe(true);
  });
});
