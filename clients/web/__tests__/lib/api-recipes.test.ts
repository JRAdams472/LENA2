import {
  api,
  ApiError,
  setAuthTokenGetter,
} from "@/lib/api";

const mockFetch = global.fetch as jest.Mock;

function mockGraphQL(data: object | null, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: {
      get: (name: string) =>
        name === "content-type" ? "application/json" : null,
    },
    json: async () => ({ data }),
  };
}

function lastRequestBody(callIndex = -1) {
  const calls = mockFetch.mock.calls;
  const [, init] = calls[calls.length + callIndex];
  return JSON.parse((init as RequestInit).body as string);
}

const gqlCategory = {
  id: "1",
  name: "Dairy",
  description: null,
  isActive: true,
};

function gqlItem(over: Record<string, unknown> = {}) {
  return {
    id: "1",
    name: "Milk",
    brand: { id: "2", name: "Acme" },
    upc12: null,
    upc14: null,
    unit: "ea",
    category: gqlCategory,
    nutrients: [],
    flavors: [],
    ...over,
  };
}

function gqlRecipe(over: Record<string, unknown> = {}) {
  return {
    id: "1",
    name: "Pancakes",
    description: "Breakfast",
    servings: 4,
    prepTimeMinutes: 10,
    cookTimeMinutes: 15,
    isFavorite: false,
    items: [
      {
        quantity: 2,
        unit: "cup",
        notes: "sifted",
        isOptional: false,
        item: gqlItem({ id: "5", name: "Flour" }),
      },
    ],
    steps: [
      { stepNumber: 1, instruction: "Mix" },
      { stepNumber: 2, instruction: "Cook" },
    ],
    ...over,
  };
}

function recipesPage(items: object[], totalCount = items.length) {
  return {
    recipes: {
      items,
      pageInfo: { pageNumber: 1, pageSize: 200, totalCount },
    },
  };
}

describe("api client: recipes", () => {
  beforeEach(() => {
    mockFetch.mockReset();
    setAuthTokenGetter(() => null);
  });

  it("getRecipesPaged maps rows", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL(
        recipesPage([
          gqlRecipe({ id: "1", name: "Pancakes" }),
          gqlRecipe({ id: "2", name: "Soup", items: null, steps: null }),
        ])
      )
    );

    const result = await api.getRecipesPaged(1, 200);
    const recipes = result.items;

    expect(recipes).toHaveLength(2);
    expect(recipes[0].recipeName).toBe("Pancakes");
    expect(recipes[0].recipeItems?.[0].itemID).toBe(5);
    expect(recipes[0].recipeItems?.[0].itemName).toBe("Flour");
    expect(recipes[0].recipeItems?.[0].itemBrand).toBe("Acme");
    expect(recipes[0].recipeItems?.[0].notes).toBe("sifted");
    expect(recipes[0].recipeSteps?.[1].instruction).toBe("Cook");
    expect(recipes[1].recipeItems).toEqual([]);
  });

  it("getRecipesPaged maps a recipe item with a null item", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL(
        recipesPage([
          gqlRecipe({
            items: [
              {
                quantity: 1,
                unit: "ea",
                notes: null,
                isOptional: true,
                item: null,
              },
            ],
          }),
        ])
      )
    );

    const recipes = (await api.getRecipesPaged(1, 200)).items;
    const ri = recipes[0].recipeItems?.[0];
    expect(ri?.itemID).toBeNull();
    expect(ri?.itemName).toBeNull();
    expect(ri?.itemBrand).toBeNull();
    expect(ri?.item).toBeNull();
    expect(ri?.isOptional).toBe(true);
  });

  it("getRecipesPaged sends mealType to the recipes query", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL(recipesPage([gqlRecipe()])));

    const result = await api.getRecipesPaged(1, 10, undefined, undefined, undefined, undefined, "Dinner");

    const body = lastRequestBody();
    expect(body.query).toContain("mealType: $mealType");
    expect(body.variables.mealType).toBe("Dinner");
    expect(result.items).toHaveLength(1);
  });

  it("getRecipesPaged hits the server when no filters are given", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({
        recipes: {
          items: [gqlRecipe()],
          pageInfo: { pageNumber: 2, pageSize: 10, totalCount: 25 },
        },
      })
    );

    const result = await api.getRecipesPaged(2, 10);

    expect(lastRequestBody().variables).toEqual({
      page: 2, pageSize: 10, search: null, categoryIds: null, isFavorite: null, searchMode: "keyword", mealType: null, sort: null, sortDesc: null, householdOnly: null,
    });
    expect(result.totalPages).toBe(3);
    expect(result.items[0].recipeID).toBe(1);
  });

  it("getRecipesPaged sends the search term to the server", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL(recipesPage([gqlRecipe({ id: "1", name: "Pancakes" })]))
    );

    const result = await api.getRecipesPaged(1, 10, "pan");

    expect(lastRequestBody().variables).toEqual({
      page: 1, pageSize: 10, search: "pan", categoryIds: null, isFavorite: null, searchMode: "keyword", mealType: null, sort: null, sortDesc: null, householdOnly: null,
    });
    expect(result.items[0].recipeName).toBe("Pancakes");
  });

  it("getRecipesPaged sends isFavorite to the server", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL(recipesPage([gqlRecipe({ id: "2", name: "Soup", isFavorite: true })]))
    );

    const result = await api.getRecipesPaged(1, 10, undefined, true);

    expect(lastRequestBody().variables).toEqual({
      page: 1, pageSize: 10, search: null, categoryIds: null, isFavorite: true, searchMode: "keyword", mealType: null, sort: null, sortDesc: null, householdOnly: null,
    });
    expect(result.items[0].recipeName).toBe("Soup");
  });

  it("getRecipesPaged sends categoryIds to the server", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL(recipesPage([gqlRecipe({ id: "3", name: "Tacos" })]))
    );

    const result = await api.getRecipesPaged(1, 10, undefined, undefined, [21, 40]);

    expect(lastRequestBody().variables).toEqual({
      page: 1, pageSize: 10, search: null, categoryIds: ["21", "40"], isFavorite: null, searchMode: "keyword", mealType: null, sort: null, sortDesc: null, householdOnly: null,
    });
    expect(result.items[0].recipeName).toBe("Tacos");
  });

  it("getRecipesPaged omits empty category filters", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL(recipesPage([gqlRecipe()])));

    await api.getRecipesPaged(1, 10, undefined, undefined, []);

    expect(lastRequestBody().variables).toEqual({
      page: 1, pageSize: 10, search: null, categoryIds: null, isFavorite: null, searchMode: "keyword", mealType: null, sort: null, sortDesc: null, householdOnly: null,
    });
  });

  it("getRecipesPaged maps recipe categories", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL(
        recipesPage([
          gqlRecipe({
            categories: [
              {
                id: "21",
                name: "Mexican",
                group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 },
              },
            ],
          }),
        ])
      )
    );

    const result = await api.getRecipesPaged(1, 10);

    expect(result.items[0].categories).toHaveLength(1);
    expect(result.items[0].categories?.[0].categoryName).toBe("Mexican");
    expect(result.items[0].categories?.[0].group.groupName).toBe("Cuisine");
    expect(result.items[0].categories?.[0].group.exclusive).toBe(true);
  });

  it("getRecipe fetches a single recipe", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }));

    const recipe = await api.getRecipe(1);

    expect(lastRequestBody().variables).toEqual({ id: "1", view: "effective" });
    expect(recipe.recipeID).toBe(1);
    expect(recipe.servings).toBe(4);
    expect(recipe.isActive).toBe(true);
  });

  it("getRecipe passes the canonical view through", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }));

    await api.getRecipe(1, "canonical");

    expect(lastRequestBody().variables).toEqual({ id: "1", view: "canonical" });
  });

  it("getRecipe throws ApiError 404 when missing", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ recipe: null }));

    const error = await api.getRecipe(9).catch((e) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).status).toBe(404);
    expect((error as ApiError).message).toContain("Recipe 9 not found");
  });

  it("getRecipeNutrition maps totals and completeness", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({
        recipeNutrition: {
          entries: [
            { name: "Calories", unit: "kcal", amount: 420.5 },
            { name: "Protein", unit: "g", amount: 24.25 },
          ],
          completeness: {
            coveredMassGrams: 180,
            totalMassGrams: 240,
            fraction: 0.75,
            unknownMassLineCount: 1,
            unmeasurableLines: [],
          },
          warnings: ["1 line skipped"],
        },
      })
    );

    const nutrition = await api.getRecipeNutrition(5);

    expect(lastRequestBody().variables).toEqual({ recipeId: "5" });
    expect(lastRequestBody().query).toContain("recipeNutrition");
    expect(nutrition.entries[0]).toEqual({ name: "Calories", unit: "kcal", amount: 420.5 });
    expect(nutrition.completeness).toEqual({
      coveredMassGrams: 180,
      totalMassGrams: 240,
      fraction: 0.75,
      unknownMassLineCount: 1,
      unmeasurableLines: [],
    });
    expect(nutrition.warnings).toEqual(["1 line skipped"]);
  });

  it("createRecipe posts the mapped input", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({ createRecipe: gqlRecipe() })
    );

    const recipe = await api.createRecipe({
      recipeID: 0,
      householdId: null,
      status: "approved",
      submittedByMe: false,
      rejectionReason: null,
      submittedAt: null,
      recipeName: "Pancakes",
      description: "Breakfast",
      servings: 4,
      prepTimeMinutes: 10,
      cookTimeMinutes: 15,
      isActive: true,
      isFavorite: false,
      selectionCount: 0,
      personalSelectionCount: 0,
      myRating: null,
      averageRating: null,
      ratingCount: 0,
      recipeItems: [
        {
          recipeID: 0,
          itemID: 5,
          quantity: 2,
          unitOfMeasure: "cup",
          notes: "sifted",
          isOptional: false,
        },
      ],
      recipeSteps: [
        {
          recipeStepID: 1,
          recipeID: 0,
          stepNumber: 1,
          instruction: "Mix",
          createdBy: "",
          createDate: "",
          lastUpdatedBy: null,
          lastUpdatedDate: null,
        },
      ],
    });

    expect(lastRequestBody().variables).toEqual({
      input: {
        name: "Pancakes",
        description: "Breakfast",
        servings: 4,
        prepTimeMinutes: 10,
        cookTimeMinutes: 15,
        categoryIds: null,
        items: [
          {
            itemId: "5",
            ingredientId: null,
            quantity: 2,
            unit: "cup",
            section: null,
            displayOrder: 1,
            notes: "sifted",
            isOptional: false,
          },
        ],
        steps: [
          {
            stepNumber: 1,
            instruction: "Mix",
            durationMinutes: null,
            stepType: null,
            isPassive: false,
            dependsOnStepNumber: null,
            appliance: null,
          },
        ],
      },
    });
    expect(recipe.recipeName).toBe("Pancakes");
  });

  it("updateRecipe fetches then posts the merged input", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({ updateRecipe: gqlRecipe({ name: "Waffles" }) })
      );

    const recipe = await api.updateRecipe(1, { recipeName: "Waffles" });

    expect(mockFetch).toHaveBeenCalledTimes(2);
    expect(lastRequestBody().variables.id).toBe("1");
    expect(lastRequestBody().variables.input.name).toBe("Waffles");
    expect(lastRequestBody().variables.input.items).toHaveLength(1);
    expect(recipe.recipeName).toBe("Waffles");
  });

  it("deleteRecipe posts the id and resolves null", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ deleteRecipe: true }));

    const result = await api.deleteRecipe(1);
    expect(lastRequestBody().variables).toEqual({ id: "1" });
    expect(result).toBeNull();
  });

  it("getRecipeItems returns the recipe's items", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }));

    const items = await api.getRecipeItems(1);
    expect(items).toHaveLength(1);
    expect(items[0].itemID).toBe(5);
  });

  it("addRecipeItem appends the item and returns it", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      // updateRecipe re-fetches the recipe before posting.
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({
          updateRecipe: gqlRecipe({
            items: [
              {
                quantity: 2,
                unit: "cup",
                notes: "sifted",
                isOptional: false,
                item: gqlItem({ id: "5", name: "Flour" }),
              },
              {
                quantity: 1,
                unit: "ea",
                notes: null,
                isOptional: true,
                item: gqlItem({ id: "8", name: "Egg" }),
              },
            ],
          }),
        })
      );

    const item = await api.addRecipeItem(1, {
      itemId: 8,
      portion: 1,
      unit: "ea",
      isOptional: true,
    });

    expect(lastRequestBody().variables.input.items).toHaveLength(2);
    expect(lastRequestBody().variables.input.items[1]).toEqual({
      itemId: "8",
      ingredientId: null,
      quantity: 1,
      unit: "ea",
      section: null,
      displayOrder: 2,
      notes: null,
      isOptional: true,
    });
    expect(item.itemID).toBe(8);
  });

  it("addRecipeItem falls back when the updated recipe lacks the item", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({ updateRecipe: gqlRecipe({ items: [] }) })
      );

    const item = await api.addRecipeItem(1, {
      itemId: 8,
      portion: 3,
      unit: null,
      isOptional: false,
    });

    expect(item.itemID).toBe(8);
    expect(item.quantity).toBe(3);
    expect(item.unitOfMeasure).toBeNull();
  });

  it("removeRecipeItem filters the item out and updates", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({ updateRecipe: gqlRecipe({ items: [] }) })
      );

    await api.removeRecipeItem(1, { itemID: 5 });

    expect(lastRequestBody().variables.input.items).toHaveLength(0);
  });

  it("getRecipeSteps returns the recipe's steps", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }));

    const steps = await api.getRecipeSteps(1);
    expect(steps).toHaveLength(2);
    expect(steps[0].instruction).toBe("Mix");
  });

  it("addRecipeStep appends a step and returns it", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({ updateRecipe: gqlRecipe() })
      );

    const step = await api.addRecipeStep(1, {
      stepNumber: 3,
      instruction: "Serve",
    });

    expect(lastRequestBody().variables.input.steps).toEqual([
      {
        stepNumber: 1,
        instruction: "Mix",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
      {
        stepNumber: 2,
        instruction: "Cook",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
      {
        stepNumber: 3,
        instruction: "Serve",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
    ]);
    expect(step.stepNumber).toBe(3);
    expect(step.instruction).toBe("Serve");
    expect(step.recipeID).toBe(1);
  });

  it("updateRecipeStep replaces the matching step", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({ updateRecipe: gqlRecipe() })
      );

    const step = await api.updateRecipeStep(1, 2, {
      stepNumber: 2,
      instruction: "Bake",
    });

    expect(lastRequestBody().variables.input.steps).toEqual([
      {
        stepNumber: 1,
        instruction: "Mix",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
      {
        stepNumber: 2,
        instruction: "Bake",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
    ]);
    expect(step.instruction).toBe("Bake");
  });

  it("deleteRecipeStep removes the matching step", async () => {
    mockFetch
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(mockGraphQL({ recipe: gqlRecipe() }))
      .mockResolvedValueOnce(
        mockGraphQL({ updateRecipe: gqlRecipe() })
      );

    await api.deleteRecipeStep(1, 1);

    expect(lastRequestBody().variables.input.steps).toEqual([
      {
        stepNumber: 2,
        instruction: "Cook",
        durationMinutes: null,
        stepType: null,
        isPassive: false,
        dependsOnStepNumber: null,
        appliance: null,
      },
    ]);
  });

  it("getRecipeCategoryGroups maps groups and categories", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({
        recipeCategoryGroups: [
          {
            id: "3",
            name: "Cuisine",
            exclusive: true,
            displayOrder: 6,
            categories: [
              { id: "21", name: "Mexican", group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 } },
              { id: "22", name: "Italian", group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 } },
            ],
          },
        ],
      })
    );

    const groups = await api.getRecipeCategoryGroups();

    expect(groups).toHaveLength(1);
    expect(groups[0].groupName).toBe("Cuisine");
    expect(groups[0].exclusive).toBe(true);
    expect(groups[0].categories.map((c) => c.categoryName)).toEqual(["Mexican", "Italian"]);
  });

  it("setRecipeCategories sends the assignment and maps the recipe", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({ setRecipeCategories: gqlRecipe({ name: "Tacos" }) })
    );

    const recipe = await api.setRecipeCategories(9, [21, 40]);

    expect(lastRequestBody().variables).toEqual({
      recipeId: "9",
      categoryIds: ["21", "40"],
    });
    expect(recipe.recipeName).toBe("Tacos");
  });

  it("recordView fires the view mutation", async () => {
    mockFetch.mockResolvedValueOnce(mockGraphQL({ recordView: true }));

    await api.recordView("recipe", 9);

    const body = lastRequestBody();
    expect(body.query).toContain("recordView");
    expect(body.variables).toEqual({ entityType: "recipe", entityId: "9" });
  });

  it("createRecipeCategoryGroup sends admin input", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({
        createRecipeCategoryGroup: { id: "9", name: "Season", exclusive: true, displayOrder: 7 },
      })
    );

    const group = await api.createRecipeCategoryGroup({ name: "Season", exclusive: true, displayOrder: 7 });

    expect(lastRequestBody().variables).toEqual({
      input: { name: "Season", exclusive: true, displayOrder: 7 },
    });
    expect(group.groupName).toBe("Season");
  });

  it("createRecipeCategory targets its group", async () => {
    mockFetch.mockResolvedValueOnce(
      mockGraphQL({
        createRecipeCategory: {
          id: "30", name: "Thai",
          group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 },
        },
      })
    );

    const cat = await api.createRecipeCategory(3, "Thai");

    expect(lastRequestBody().variables).toEqual({
      input: { groupId: "3", name: "Thai" },
    });
    expect(cat.categoryName).toBe("Thai");
  });

  it("updateRecipeInput carries categoryIds from the recipe", async () => {
    mockFetch
      .mockResolvedValueOnce(
        mockGraphQL({
          recipe: gqlRecipe({
            categories: [
              { id: "21", name: "Mexican", group: { id: "3", name: "Cuisine", exclusive: true, displayOrder: 6 } },
            ],
          }),
        })
      )
      .mockResolvedValueOnce(mockGraphQL({ updateRecipe: gqlRecipe() }));

    await api.updateRecipe(1, { recipeName: "Renamed" });

    expect(lastRequestBody().variables.input.categoryIds).toEqual(["21"]);
  });
});
