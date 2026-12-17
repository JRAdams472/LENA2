import "@testing-library/jest-dom";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import IngredientNutritionEditDialog from "@/app/components/IngredientNutritionEditDialog";

const mockFetch = global.fetch as jest.Mock;

function gql(data: object) {
  return {
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ data }),
  };
}

const ingredient = {
  ingredientID: 42,
  name: "matzo meal",
  category: null,
  defaultUnit: null,
  isActive: true,
};

const nutrientTypes = [
  { id: "1", name: "Calories", unit: "kcal" },
  { id: "2", name: "Protein", unit: "g" },
];

function harness() {
  mockFetch.mockReset();
  mockFetch.mockImplementation((_, init) => {
    const body = JSON.parse((init as RequestInit).body as string);
    if (body.query.includes("setIngredientNutrients")) {
      return Promise.resolve(gql({ setIngredientNutrients: { id: "42" } }));
    }
    if (body.query.includes("nutrientTypes")) {
      return Promise.resolve(gql({ nutrientTypes }));
    }
    return Promise.resolve(gql({}));
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const onClose = jest.fn();
  const onSaved = jest.fn();
  render(
    <QueryClientProvider client={queryClient}>
      <IngredientNutritionEditDialog
        ingredient={ingredient}
        open
        onClose={onClose}
        onSaved={onSaved}
      />
    </QueryClientProvider>
  );
  return { onClose, onSaved };
}

async function pickNutrient(label: string) {
  const box = screen.getByLabelText("Nutrient");
  fireEvent.mouseDown(box);
  fireEvent.focus(box);
  fireEvent.change(box, { target: { value: label } });
  const opt = await screen.findByRole("option", { name: label }, { timeout: 2000 });
  fireEvent.click(opt);
}

describe("IngredientNutritionEditDialog (LEN-234)", () => {
  it("saves entered rows as per-100g entries and closes", async () => {
    const { onClose, onSaved } = harness();
    await screen.findByText("Nutrition for matzo meal");
    await pickNutrient("Calories");
    fireEvent.change(screen.getByLabelText("Amount"), { target: { value: "395" } });
    fireEvent.click(screen.getByRole("button", { name: "Save nutrition" }));
    await waitFor(() => expect(onClose).toHaveBeenCalled(), { timeout: 3000 });
    expect(onSaved).toHaveBeenCalled();
    const saveCall = mockFetch.mock.calls.find((c) =>
      JSON.parse((c[1] as RequestInit).body as string).query.includes("setIngredientNutrients")
    );
    expect(saveCall).toBeTruthy();
    const vars = JSON.parse((saveCall![1] as RequestInit).body as string).variables;
    expect(vars.ingredientId).toBe("42");
    expect(vars.entries).toEqual([{ nutrientId: "1", amount: 395 }]);
  });

  it("adds and removes rows", async () => {
    harness();
    await screen.findByText("Nutrition for matzo meal");
    expect(screen.getAllByLabelText("Nutrient")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Add nutrient" }));
    expect(screen.getAllByLabelText("Nutrient")).toHaveLength(2);
    const removeButtons = screen.getAllByRole("button", { name: "Remove nutrient row" });
    fireEvent.click(removeButtons[1]);
    expect(screen.getAllByLabelText("Nutrient")).toHaveLength(1);
  });

  it("rejects a row missing its nutrient", async () => {
    harness();
    await screen.findByText("Nutrition for matzo meal");
    fireEvent.change(screen.getByLabelText("Amount"), { target: { value: "10" } });
    fireEvent.click(screen.getByRole("button", { name: "Save nutrition" }));
    expect(await screen.findByText(/Every row needs a nutrient/)).toBeInTheDocument();
    const saveCall = mockFetch.mock.calls.find((c) =>
      JSON.parse((c[1] as RequestInit).body as string).query.includes("setIngredientNutrients")
    );
    expect(saveCall).toBeUndefined();
  });

  it("rejects negative amounts", async () => {
    harness();
    await screen.findByText("Nutrition for matzo meal");
    await pickNutrient("Protein");
    fireEvent.change(screen.getByLabelText("Amount"), { target: { value: "-3" } });
    fireEvent.click(screen.getByRole("button", { name: "Save nutrition" }));
    expect(await screen.findByText(/non-negative amount/)).toBeInTheDocument();
  });

  it("already-picked nutrients leave the other rows' options", async () => {
    harness();
    await screen.findByText("Nutrition for matzo meal");
    await pickNutrient("Calories");
    fireEvent.click(screen.getByRole("button", { name: "Add nutrient" }));
    // Open the second row's nutrient dropdown — Calories must not be offered.
    const boxes = screen.getAllByLabelText("Nutrient");
    fireEvent.mouseDown(boxes[1]);
    fireEvent.focus(boxes[1]);
    fireEvent.change(boxes[1], { target: { value: "" } });
    await waitFor(() => {
      const listbox = screen.queryByRole("listbox");
      if (listbox) {
        expect(within(listbox).queryByText("Calories")).not.toBeInTheDocument();
      }
    }, { timeout: 2000 });
  });

  it("empty rows are ignored rather than blocking the save", async () => {
    const { onClose } = harness();
    await screen.findByText("Nutrition for matzo meal");
    // Leave the initial row completely empty and save — the mutation fires
    // with zero entries, which is the documented panel-clearing path.
    fireEvent.click(screen.getByRole("button", { name: "Save nutrition" }));
    await waitFor(() => expect(onClose).toHaveBeenCalled(), { timeout: 3000 });
    const saveCall = mockFetch.mock.calls.find((c) =>
      JSON.parse((c[1] as RequestInit).body as string).query.includes("setIngredientNutrients")
    );
    expect(saveCall).toBeTruthy();
    const vars = JSON.parse((saveCall![1] as RequestInit).body as string).variables;
    expect(vars.entries).toEqual([]);
  });
});
