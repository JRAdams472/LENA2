"use client";

import { use, useMemo, useState, useEffect, Fragment } from "react";
import type { KeyboardEvent } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { useRouter } from "next/navigation";
import Link from "next/link";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Paper from "@mui/material/Paper";
import Typography from "@mui/material/Typography";
import TextField from "@mui/material/TextField";
import FormControl from "@mui/material/FormControl";
import InputLabel from "@mui/material/InputLabel";
import Select from "@mui/material/Select";
import MenuItem from "@mui/material/MenuItem";
import Chip from "@mui/material/Chip";
import Alert from "@mui/material/Alert";
import Dialog from "@mui/material/Dialog";
import CircularProgress from "@mui/material/CircularProgress";
import IconButton from "@mui/material/IconButton";
import useMediaQuery from "@mui/material/useMediaQuery";
import { useTheme } from "@mui/material/styles";
import DeleteIcon from "@mui/icons-material/Delete";
import EditOutlinedIcon from "@mui/icons-material/EditOutlined";
import AutoAwesomeIcon from "@mui/icons-material/AutoAwesome";
import CloseIcon from "@mui/icons-material/Close";
import CheckIcon from "@mui/icons-material/Check";
import PrintIcon from "@mui/icons-material/Print";
import ContentCopyIcon from "@mui/icons-material/ContentCopy";
import LocalFireDepartmentOutlinedIcon from "@mui/icons-material/LocalFireDepartmentOutlined";
import Autocomplete from "@mui/material/Autocomplete";
import * as aiSuggest from "@/lib/ai/suggest";
import { useLocalEngineReady } from "@/lib/ai/engineStore";
import { api } from "@/lib/api";
import { AllergyWarningChip } from "@/app/components/AllergyWarning";
import { brandedName, brandSuffix, fmtDate, fmtQty } from "@/lib/format";
import ConfirmDialog from "@/app/components/ConfirmDialog";
import RecipeAutocomplete from "@/app/components/RecipeAutocomplete";
import { RecipeCardButton } from "@/app/components/RecipeCardDialog";
import NutritionTotalsDialog from "@/app/components/NutritionTotalsDialog";
import {
  MealPlan,
  MealSlot,
  MealSlotItem,
  MealPlanSuggestion,
  Recipe,
  Brand,
} from "@/lib/types";

const DAY_NAMES = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const DAY_NAMES_FULL = [
  "Sunday",
  "Monday",
  "Tuesday",
  "Wednesday",
  "Thursday",
  "Friday",
  "Saturday",
];
const MEAL_TYPES = ["Breakfast", "Lunch", "Dinner"];
const MEAL_TYPE_IDS = [0, 1, 2];

// Mirrors notifier.slotDate on the server: a slot on weekday `day` lands
// `day - weekStartDayOfWeek` days (mod 7) after weekStartDate. Date-only
// strings parse as UTC under Date.parse — split the components and build
// a local Date instead so the rendered day never shifts.
function slotCalendarDate(
  weekStartDate: string,
  weekStartDayOfWeek: number,
  day: number
): Date | null {
  const dm = /^(\d{4})-(\d{2})-(\d{2})/.exec(weekStartDate);
  if (!dm) return null;
  const offset = (((day - weekStartDayOfWeek) % 7) + 7) % 7;
  return new Date(
    Number(dm[1]),
    Number(dm[2]) - 1,
    Number(dm[3]) + offset
  );
}

function dayHeaderLabel(plan: MealPlan, day: number): string {
  const d = slotCalendarDate(plan.weekStartDate, plan.weekStartDayOfWeek, day);
  return d === null
    ? ""
    : d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function brandItemName(item: { name: string; brand?: string | null }): string {
  return brandedName(item.brand, item.name, " — ");
}

function itemSearchEmptyText(brandId: number | null, search: string): string {
  if (brandId === null && search.length < 2) return "Type at least 2 characters";
  if (brandId !== null && search.length === 0) return "No items for this brand";
  return "No items found";
}

interface SlotDialogState {
  open: boolean;
  day: number;
  mealType: number;
  slot: MealSlot | null;
}

function SlotDialog({
  planId,
  state,
  onDirtyChange,
  onClose,
}: {
  planId: number;
  state: SlotDialogState;
  onDirtyChange: (dirty: boolean) => void;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { slot, day, mealType } = state;

  const groupsQuery = useQuery({
    queryKey: ["recipe-category-groups"],
    queryFn: api.getRecipeCategoryGroups,
    staleTime: 60_000,
  });

  const [categoryFilter, setCategoryFilter] = useState<string>("");
  const [newItemId, setNewItemId] = useState<string>("");
  const [newQty, setNewQty] = useState<string>("");
  const [newUnit, setNewUnit] = useState<string>("");
  const [brandId, setBrandId] = useState<number | null>(null);
  const [brandInput, setBrandInput] = useState("");
  const [debouncedBrandInput, setDebouncedBrandInput] = useState("");
  const [itemSearch, setItemSearch] = useState("");
  const [debouncedItemSearch, setDebouncedItemSearch] = useState("");

  const brandsQuery = useQuery({
    queryKey: ["item-brands", brandInput],
    queryFn: () =>
      brandInput === ""
        ? api.getFrequentBrands(10)
        : api.getBrands(brandInput),
  });

  const brandOptions = brandsQuery.data ?? [];
  const selectedBrand =
    brandId === null
      ? null
      : brandOptions.find((b) => b.brandID === brandId) ?? null;

  const searchQuery = useQuery({
    queryKey: ["items-search", debouncedItemSearch, brandId],
    queryFn: () =>
      api.searchItems(
        debouncedItemSearch,
        brandId ?? undefined,
        brandId !== null && debouncedItemSearch.length === 0 ? 100 : 50
      ),
    enabled: brandId !== null || debouncedItemSearch.length >= 2,
  });

  useEffect(() => {
    const timer = setTimeout(() => setDebouncedItemSearch(itemSearch), 300);
    return () => clearTimeout(timer);
  }, [itemSearch]);

  useEffect(() => {
    const timer = setTimeout(() => setDebouncedBrandInput(brandInput), 300);
    return () => clearTimeout(timer);
  }, [brandInput]);

  useEffect(() => {
    if (debouncedItemSearch.trim()) {
      void api.recordSearch("item", debouncedItemSearch);
    }
  }, [debouncedItemSearch]);

  useEffect(() => {
    if (debouncedBrandInput.trim()) {
      void api.recordSearch("brand", debouncedBrandInput);
    }
  }, [debouncedBrandInput]);

  const [recipe, setRecipe] = useState<Recipe | null>(slot?.recipe ?? null);

  const selectedRecipeId = recipe?.recipeID ?? null;

  const recipeDetailQuery = useQuery({
    queryKey: ["recipe", selectedRecipeId],
    queryFn: () => (selectedRecipeId ? api.getRecipe(selectedRecipeId) : null),
    enabled: selectedRecipeId !== null,
  });

  const selectedRecipe = recipeDetailQuery.data ?? recipe;
  const [selectedOptionalIds, setSelectedOptionalIds] = useState<string[]>(
    () =>
      (slot?.mealSlotItems?.filter((i) => i.isFromRecipe) ?? []).map((i) =>
        String(i.itemID)
      )
  );
  const [servings, setServings] = useState<string>(
    String(slot?.servings ?? 1)
  );
  const [replacementNote, setReplacementNote] = useState(
    slot?.replacementNote ?? ""
  );
  const [adhoc, setAdhoc] = useState<{ keyId: string; itemID: number; quantity: string; unit: string }[]>(
    () =>
      (slot?.mealSlotItems?.filter((i) => !i.isFromRecipe) ?? []).map((i) => ({
        keyId: crypto.randomUUID(),
        itemID: i.itemID ?? 0,
        quantity: String(i.quantity),
        unit: i.unitOfMeasure ?? "",
      }))
  );

  const [removeConfirmOpen, setRemoveConfirmOpen] = useState(false);

  // Dirty detection: snapshot the slot's persisted values and compare the
  // editable fields against them — lets the parent confirm before a
  // backdrop-click or Escape discards real edits.
  const initialSig = useMemo(
    () =>
      JSON.stringify({
        r: slot?.recipeID ?? null,
        s: String(slot?.servings ?? 1),
        n: slot?.replacementNote ?? "",
        o: (slot?.mealSlotItems?.filter((i) => i.isFromRecipe) ?? [])
          .map((i) => String(i.itemID))
          .sort(),
        a: (slot?.mealSlotItems?.filter((i) => !i.isFromRecipe) ?? []).map(
          (i) => `${i.itemID}:${i.quantity}:${i.unitOfMeasure ?? ""}`
        ),
      }),
    [slot]
  );
  const currentSig = JSON.stringify({
    r: selectedRecipeId,
    s: servings,
    n: replacementNote,
    o: [...selectedOptionalIds].sort(),
    a: adhoc.map((a) => `${a.itemID}:${a.quantity}:${a.unit}`),
  });
  useEffect(() => {
    onDirtyChange(currentSig !== initialSig);
  }, [currentSig, initialSig, onDirtyChange]);

  const slotSaveMutation = useMutation({
    mutationFn: async () => {
      const rid = selectedRecipeId;
      const slotServings = Number(servings) > 0 ? Number(servings) : 1;
      const recipeOptional = selectedRecipe?.recipeItems?.filter((ri) => ri.isOptional) ?? [];

      const desiredItems = [
        ...selectedOptionalIds.flatMap((oid) => {
          const ri = recipeOptional.find((r) => String(r.itemID) === oid);
          return ri
            ? [{ itemID: Number(oid), quantity: Number(ri.quantity), unitOfMeasure: ri.unitOfMeasure, isFromRecipe: true }]
            : [];
        }),
        ...adhoc.map((a) => ({
          itemID: a.itemID,
          quantity: Number(a.quantity),
          unitOfMeasure: a.unit,
          isFromRecipe: false,
        })),
      ];

      if (!slot) {
        // New slot: addMealSlot has no items field, so the lines still go
        // in as separate calls — there is nothing pre-existing to lose.
        const created = await api.addMealSlot(planId, {
          dayOfWeek: day,
          mealType,
          recipeID: rid,
          servings: slotServings,
          replacementNote: replacementNote || null,
        } as Omit<MealSlot, "mealSlotID" | "mealPlanID" | "mealPlan" | "recipe" | "mealSlotItems">);
        for (const i of desiredItems) {
          await api.addMealSlotItem(created.mealSlotID, i);
        }
        return created;
      }

      // Existing slot: one atomic mutation — the slot row and any
      // unchanged item rows keep their IDs.
      return api.updateMealSlot(
        planId,
        slot.mealSlotID,
        {
          dayOfWeek: day,
          mealType,
          recipeID: rid,
          servings: slotServings,
          replacementNote: replacementNote || null,
        },
        desiredItems
      );
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["mealPlan", planId] });
      queryClient.invalidateQueries({ queryKey: ["mealSlotNutrition"] });
      queryClient.invalidateQueries({ queryKey: ["mealPlanDayNutrition"] });
      onClose();
    },
  });

  const deleteSlotMutation = useMutation({
    mutationFn: () =>
      slot ? api.deleteMealSlot(slot.mealPlanID, slot.mealSlotID) : Promise.resolve(),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["mealPlan", planId] });
      queryClient.invalidateQueries({ queryKey: ["mealSlotNutrition"] });
      queryClient.invalidateQueries({ queryKey: ["mealPlanDayNutrition"] });
      onClose();
    },
  });

  const optionalItems = useMemo(
    () => selectedRecipe?.recipeItems?.filter((ri) => ri.isOptional) ?? [],
    [selectedRecipe]
  );

  const neededItemIds = useMemo(() => {
    const ids = new Set<number>();
    for (const oi of optionalItems) {
      if (oi.itemID != null) ids.add(oi.itemID);
    }
    for (const a of adhoc) ids.add(a.itemID);
    for (const oid of selectedOptionalIds) ids.add(Number(oid));
    return [...ids].sort((a, b) => a - b);
  }, [optionalItems, adhoc, selectedOptionalIds]);

  const itemsQuery = useQuery({
    queryKey: ["items-by-ids", neededItemIds],
    queryFn: () => api.getItemsByIds(neededItemIds),
    enabled: neededItemIds.length > 0,
  });

  // The item the ad-hoc picker currently points at — its inventory unit
  // drives the Unit field (read-only) so quantities can't be recorded in
  // a unit the item isn't stocked in.
  const pickedItem =
    searchQuery.data?.find((item) => String(item.itemID) === newItemId) ??
    null;

  const handleAddAdhoc = () => {
    if (newItemId !== "" && newQty !== "") {
      setAdhoc((prev) => [
        ...prev,
        {
          keyId: crypto.randomUUID(),
          itemID: Number(newItemId),
          quantity: newQty,
          unit: pickedItem?.unit || newUnit,
        },
      ]);
      setNewItemId("");
      setNewQty("");
      setNewUnit("");
      setBrandId(null);
      setItemSearch("");
      setDebouncedItemSearch("");
    }
  };

  const handleRemoveAdhoc = (index: number) => {
    setAdhoc((prev) => prev.filter((_, i) => i !== index));
  };

  return (
    <>
      <Paper
        sx={{
          p: 3,
          minWidth: { xs: 0, sm: 400 },
          width: "min(600px, calc(100vw - 16px))",
          maxWidth: 600,
          maxHeight: "90vh",
          overflowY: "auto",
        }}
      >
        <Typography variant="h6" gutterBottom>
          {DAY_NAMES[day]} - {MEAL_TYPES[mealType]}
        </Typography>

        {(slotSaveMutation.error || deleteSlotMutation.error) && (
          <Alert severity="error" sx={{ mb: 2 }}>
            {((slotSaveMutation.error ?? deleteSlotMutation.error) as Error).message}
          </Alert>
        )}

        <Box sx={{ mb: 2 }}>
          {(groupsQuery.data ?? []).length > 0 && (
            <FormControl fullWidth size="small" sx={{ mb: 1 }}>
              <InputLabel id="category-filter-label">Filter by Category</InputLabel>
              <Select
                labelId="category-filter-label"
                label="Filter by Category"
                value={categoryFilter}
                onChange={(e) => setCategoryFilter(e.target.value as string)}
              >
                <MenuItem value="">
                  <em>All categories</em>
                </MenuItem>
                {(groupsQuery.data ?? []).flatMap((g) =>
                  g.categories.map((c) => (
                    <MenuItem key={c.categoryID} value={String(c.categoryID)}>
                      {g.groupName}: {c.categoryName}
                    </MenuItem>
                  ))
                )}
              </Select>
            </FormControl>
          )}
          <RecipeAutocomplete
            value={recipe}
            onChange={(v) => {
              setRecipe(v);
              setSelectedOptionalIds([]);
              if (v) void api.recordSelection("recipe", v.recipeID);
            }}
            mealType={MEAL_TYPES[mealType]}
            categoryIds={
              categoryFilter === "" ? undefined : [Number(categoryFilter)]
            }
            sx={{ mb: 1 }}
          />
          <Button
            size="small"
            component={Link}
            href="/member/recipes?create=1"
          >
            + Create New Recipe
          </Button>
          <Typography variant="caption" color="text.secondary">
            New recipes are created on the Recipes page — add ingredients and
            steps there, then come back and pick it here.
          </Typography>
        </Box>

        {recipe !== null && optionalItems.length > 0 && (
          <FormControl fullWidth size="small" sx={{ mb: 2 }}>
            <InputLabel id="optional-select-label">Include Optional Ingredients</InputLabel>
            <Select
              labelId="optional-select-label"
              label="Include Optional Ingredients"
              multiple
              value={selectedOptionalIds}
              onChange={(e) =>
                setSelectedOptionalIds(
                  typeof e.target.value === "string"
                    ? [e.target.value]
                    : (e.target.value as string[])
                )
              }
              renderValue={(selected) => (
                <Box sx={{ display: "flex", flexWrap: "wrap", gap: 0.5 }}>
                  {(selected as string[]).map((value) => {
                    const item = itemsQuery.data?.find(
                      (i) => String(i.itemID) === value
                    );
                    return (
                      <Chip
                        key={value}
                        label={item?.name ?? value}
                        size="small"
                      />
                    );
                  })}
                </Box>
              )}
            >
              {optionalItems.map((oi) => {
                const item = itemsQuery.data?.find((i) => i.itemID === oi.itemID);
                const key = oi.itemID ?? `ing-${oi.ingredientID ?? "?"}`;
                return (
                  <MenuItem key={key} value={String(oi.itemID ?? oi.ingredientID)}>
                    {item?.name ?? oi.ingredientName ?? oi.itemID} ({fmtQty(oi.quantity)} {oi.unitOfMeasure})
                  </MenuItem>
                );
              })}
            </Select>
          </FormControl>
        )}

        <TextField
          fullWidth
          size="small"
          label="Servings"
          type="number"
          value={servings}
          onChange={(e) => setServings(e.target.value)}
          helperText="Servings of the recipe planned for this slot"
          sx={{ mb: 2 }}
        />

        <TextField
          fullWidth
          size="small"
          label="Replacement Note"
          value={replacementNote}
          onChange={(e) => setReplacementNote(e.target.value)}
          sx={{ mb: 2 }}
        />

        <Typography variant="subtitle2" gutterBottom>
          Ad-hoc Additional Items
        </Typography>
        <Box sx={{ display: "flex", gap: 1, flexWrap: "wrap", mb: 1 }}>
          <Autocomplete
            size="small"
            options={brandOptions}
            getOptionLabel={(b) => (typeof b === "string" ? b : b?.brandName ?? "")}
            isOptionEqualToValue={(a, b) =>
              (typeof a === "object" && typeof b === "object" && a?.brandID === b?.brandID)
            }
            inputValue={brandInput}
            onInputChange={(_, value) => setBrandInput(value)}
            value={selectedBrand}
            onChange={(_, value) => {
              const b = value as Brand | null;
              setBrandId(b?.brandID ?? null);
              setBrandInput(b?.brandName ?? "");
              setNewItemId("");
              setNewUnit("");
              setItemSearch("");
              setDebouncedItemSearch("");
              if (b) void api.recordSelection("brand", b.brandID);
            }}
            filterOptions={(options) => options}
            loading={brandsQuery.isLoading}
            noOptionsText="No brands found"
            renderInput={(params) => (
              <TextField {...params} label="Brand" size="small" />
            )}
            sx={{ minWidth: 160 }}
          />
          <Autocomplete
            size="small"
            options={searchQuery.data ?? []}
            getOptionLabel={(item) => item?.name ?? ""}
            isOptionEqualToValue={(option, value) =>
              option?.itemID === value?.itemID
            }
            inputValue={itemSearch}
            onInputChange={(_, value) => setItemSearch(value)}
            value={pickedItem}
            onChange={(_, value) => {
              setNewItemId(value ? String(value.itemID) : "");
              setNewUnit(value ? value.unit ?? "" : "");
              if (value) void api.recordSelection("item", value.itemID);
            }}
            filterOptions={(options) => options}
            loading={searchQuery.isLoading}
            noOptionsText={itemSearchEmptyText(brandId, debouncedItemSearch)}
            renderOption={(props, item) => {
              const { key, ...liProps } = props;
              return (
                <li key={item.itemID} {...liProps}>
                  {item.name}
                  {brandSuffix(item.brand, item.name)}
                </li>
              );
            }}
            renderInput={(params) => (
              <TextField {...params} label="Item" size="small" />
            )}
            sx={{ minWidth: 260 }}
          />
          <TextField
            size="small"
            label="Qty"
            type="number"
            value={newQty}
            onChange={(e) => setNewQty(e.target.value)}
          />
          {pickedItem?.unit ? (
            // The picked item's inventory unit wins — quantities are only
            // meaningful in the unit the item is stocked in.
            <TextField
              size="small"
              label="Unit"
              value={pickedItem.unit}
              helperText="Set by the item's inventory unit"
              slotProps={{ input: { readOnly: true } }}
            />
          ) : (
            <TextField
              size="small"
              label="Unit"
              value={newUnit}
              onChange={(e) => setNewUnit(e.target.value)}
              helperText="Match the item's inventory unit"
            />
          )}
          <Button variant="outlined" onClick={handleAddAdhoc}>
            Add
          </Button>
        </Box>

        {adhoc.map((a, i) => {
          const item = itemsQuery.data?.find((it) => it.itemID === a.itemID);
          const itemName = item ? brandItemName(item) : `Item ${a.itemID}`;
          return (
            <Box
              key={a.keyId}
              sx={{ display: "flex", alignItems: "center", gap: 1, mb: 0.5 }}
            >
              <Typography variant="body2">
                {itemName} - {fmtQty(Number(a.quantity))} {a.unit}
              </Typography>
              <IconButton size="small" onClick={() => handleRemoveAdhoc(i)}>
                <DeleteIcon fontSize="small" />
              </IconButton>
            </Box>
          );
        })}

        <Box sx={{ display: "flex", gap: 1, mt: 2 }}>
          <Button
            variant="contained"
            onClick={() => slotSaveMutation.mutate()}
            disabled={slotSaveMutation.isPending || deleteSlotMutation.isPending}
          >
            Save
          </Button>
          {slot && (
            <Button
              variant="outlined"
              color="error"
              onClick={() => setRemoveConfirmOpen(true)}
              disabled={slotSaveMutation.isPending || deleteSlotMutation.isPending}
            >
              Remove Slot
            </Button>
          )}
          <Button onClick={onClose}>Cancel</Button>
        </Box>
      </Paper>

      <ConfirmDialog
        open={removeConfirmOpen}
        title="Remove this meal slot?"
        message={`The ${DAY_NAMES[day]} ${MEAL_TYPES[mealType]} slot and its items will be deleted.`}
        confirmLabel="Remove"
        destructive
        busy={deleteSlotMutation.isPending}
        onConfirm={() => deleteSlotMutation.mutate()}
        onClose={() => setRemoveConfirmOpen(false)}
      />
    </>
  );
}

export default function MealPlanDetailPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  const planId = Number(id);
  const router = useRouter();
  const queryClient = useQueryClient();
  const [slotDialog, setSlotDialog] = useState<SlotDialogState | null>(null);
  const [nutritionDialog, setNutritionDialog] = useState<
    | { kind: "meal"; slotId: number; day: number; mealType: number; recipeName: string | null }
    | { kind: "day"; day: number }
    | null
  >(null);
  const [slotDirty, setSlotDirty] = useState(false);
  const [discardConfirmOpen, setDiscardConfirmOpen] = useState(false);
  const [suggestions, setSuggestions] = useState<MealPlanSuggestion[] | null>(null);
  const [addedSuggestions, setAddedSuggestions] = useState<Set<string>>(new Set());

  const localAIReady = useLocalEngineReady();
  const aiQuery = useQuery({
    queryKey: ["aiAvailable"],
    queryFn: api.getAIAvailable,
    staleTime: 60_000,
  });
  // Suggestions run on-device when a local engine is ready, else server.
  const aiAvailable = aiQuery.data === true || localAIReady;

  const suggestMutation = useMutation({
    mutationFn: () => aiSuggest.suggestMeals(planId, 6),
    onSuccess: (batch) => {
      setAddedSuggestions(new Set());
      setSuggestions(batch);
    },
  });

  const addSuggestionMutation = useMutation({
    mutationFn: async (s: MealPlanSuggestion) => {
      const existing = planQuery.data?.mealSlots?.find(
        (x) => x.dayOfWeek === s.dayOfWeek && x.mealType === s.mealType
      );
      const payload = {
        dayOfWeek: s.dayOfWeek,
        mealType: s.mealType,
        recipeID: s.recipe.recipeID,
        servings: s.recipe.servings ?? 1,
        replacementNote: null,
      };
      if (existing) {
        return api.updateMealSlot(planId, existing.mealSlotID, payload);
      }
      return api.addMealSlot(planId, payload as Omit<MealSlot, "mealSlotID" | "mealPlanID" | "mealPlan" | "recipe" | "mealSlotItems">);
    },
    onSuccess: (_, s) => {
      queryClient.invalidateQueries({ queryKey: ["mealPlan", planId] });
      queryClient.invalidateQueries({ queryKey: ["mealSlotNutrition"] });
      queryClient.invalidateQueries({ queryKey: ["mealPlanDayNutrition"] });
      // The card stays with an "Added" state rather than vanishing —
      // silent disappearance read as the click not registering.
      setAddedSuggestions((prev) =>
        new Set(prev).add(`${s.dayOfWeek}-${s.mealType}-${s.recipe.recipeID}`)
      );
    },
  });

  const planQuery = useQuery({
    queryKey: ["mealPlan", planId],
    queryFn: () => api.getMealPlan(planId),
  });

  // The per-meal/per-day nutrition popups share one lazy query — the key
  // follows whichever target is open, so closing and reopening the same
  // target is served from cache.
  const nutritionDialogQuery = useQuery({
    queryKey:
      nutritionDialog?.kind === "meal"
        ? ["mealSlotNutrition", nutritionDialog.slotId]
        : ["mealPlanDayNutrition", planId, nutritionDialog?.kind === "day" ? nutritionDialog.day : null],
    queryFn: () => {
      if (nutritionDialog?.kind === "meal") {
        return api.getMealSlotNutrition(nutritionDialog.slotId);
      }
      if (nutritionDialog?.kind === "day") {
        return api.getMealPlanDayNutrition(planId, nutritionDialog.day);
      }
      return Promise.reject(new Error("no nutrition target"));
    },
    enabled: nutritionDialog != null,
  });

  const generateGroceryListMutation = useMutation({
    mutationFn: () => api.generateGroceryList(planId),
    onSuccess: (list) => {
      router.push(`/member/grocery-lists/${list.groceryListID}`);
    },
  });

  // Copy-last-week: duplicates the previous week's slots into this plan.
  // Existing slots are only ever removed after an explicit confirm — never
  // silently overwritten.
  const [copyConfirmOpen, setCopyConfirmOpen] = useState(false);
  const [copyNotice, setCopyNotice] = useState<string | null>(null);
  const copyLastWeekMutation = useMutation({
    mutationFn: async () => {
      const plan = planQuery.data;
      if (!plan) throw new Error("Meal plan not loaded");
      // Date arithmetic in UTC noon — immune to DST and local tz edges.
      const [y, mo, d] = plan.weekStartDate.slice(0, 10).split("-").map(Number);
      const prev = new Date(Date.UTC(y, mo - 1, d - 7, 12));
      const prevISO = `${prev.getUTCFullYear()}-${String(prev.getUTCMonth() + 1).padStart(2, "0")}-${String(prev.getUTCDate()).padStart(2, "0")}`;
      const page = await api.getMealPlansPaged(1, 100);
      const prevMeta = page.items.find(
        (p) => p.weekStartDate.slice(0, 10) === prevISO
      );
      if (!prevMeta) {
        throw new Error("No meal plan exists for the previous week");
      }
      const prevPlan = await api.getMealPlan(prevMeta.mealPlanID);
      const prevSlots = prevPlan.mealSlots ?? [];
      if (prevSlots.length === 0) {
        throw new Error("Last week's plan has no meals to copy");
      }
      for (const slot of plan.mealSlots ?? []) {
        await api.deleteMealSlot(planId, slot.mealSlotID);
      }
      for (const slot of prevSlots) {
        const payload = {
          dayOfWeek: slot.dayOfWeek,
          mealType: slot.mealType,
          recipeID: slot.recipeID,
          servings: slot.servings,
          replacementNote: slot.replacementNote,
        };
        const created = await api.addMealSlot(planId, payload as Omit<MealSlot, "mealSlotID" | "mealPlanID" | "mealPlan" | "recipe" | "mealSlotItems">);
        const items = slot.mealSlotItems ?? [];
        if (items.length > 0) {
          await api.updateMealSlot(planId, created.mealSlotID, {}, items);
        }
      }
      return prevSlots.length;
    },
    onSuccess: (count) => {
      setCopyConfirmOpen(false);
      setCopyNotice(
        `Copied ${count} meal${count === 1 ? "" : "s"} from last week.`
      );
      queryClient.invalidateQueries({ queryKey: ["mealPlan", planId] });
      queryClient.invalidateQueries({ queryKey: ["mealSlotNutrition"] });
      queryClient.invalidateQueries({ queryKey: ["mealPlanDayNutrition"] });
    },
  });
  const handleCopyLastWeek = () => {
    setCopyNotice(null);
    copyLastWeekMutation.reset();
    if ((planQuery.data?.mealSlots?.length ?? 0) > 0) {
      setCopyConfirmOpen(true);
    } else {
      copyLastWeekMutation.mutate();
    }
  };

  const planItemIds = useMemo(() => {
    const ids = new Set<number>();
    planQuery.data?.mealSlots?.forEach((s) =>
      s.mealSlotItems?.forEach((i) => {
        if (i.itemID != null) ids.add(i.itemID);
      })
    );
    return [...ids].sort((a, b) => a - b);
  }, [planQuery.data]);

  const itemsQuery = useQuery({
    queryKey: ["items-by-ids", planItemIds],
    queryFn: () => api.getItemsByIds(planItemIds),
    enabled: planItemIds.length > 0,
  });

  const findSlot = (day: number, mealType: number) =>
    planQuery.data?.mealSlots?.find(
      (s) => s.dayOfWeek === day && s.mealType === mealType
    ) ?? null;

  const itemLabel = (itemId: number) => {
    const item = itemsQuery.data?.find((i) => i.itemID === itemId);
    if (!item) return `Item ${itemId}`;
    return brandItemName(item);
  };

  const slotItemChipLabel = (it: MealSlotItem) => {
    const name = it.itemID != null ? itemLabel(it.itemID) : it.ingredientName ?? "Item";
    const qty = it.quantity ? ` - ${fmtQty(it.quantity)} ${it.unitOfMeasure ?? ""}`.trim() : "";
    return name + qty;
  };

  // Backdrop/Escape close while the form is dirty asks before discarding.
  const tryCloseSlotDialog = () => {
    if (slotDirty) {
      setDiscardConfirmOpen(true);
    } else {
      setSlotDialog(null);
    }
  };

  const theme = useTheme();
  const isNarrow = useMediaQuery(theme.breakpoints.down("sm"));

  const renderSlotCell = (day: number, mt: number) => {
    const slot = findSlot(day, mt);
    const openEditor = () =>
      setSlotDialog({ open: true, day, mealType: mt, slot });
    return (
      <Paper
        key={`${day}-${mt}`}
        {...(!slot
          ? {
              role: "button",
              tabIndex: 0,
              "aria-label": `${DAY_NAMES[day]} ${MEAL_TYPES[mt]} — add a meal`,
              onClick: openEditor,
              onKeyDown: (e: KeyboardEvent) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  openEditor();
                }
              },
            }
          : {})}
        sx={{
          p: 1,
          minHeight: 100,
          flex: 1,
          cursor: slot ? "default" : "pointer",
          border: slot ? "1px solid" : "1px dashed",
          borderColor: slot ? "primary.main" : "divider",
          // Print is a fridge-door sheet: flat paper, uniform ink-friendly
          // borders, no interaction affordances — always light regardless
          // of the app theme.
          "@media print": {
            p: 0.75,
            minHeight: 56,
            cursor: "default",
            boxShadow: "none",
            border: "1px solid #999",
            bgcolor: "#fff",
            color: "#1a1a1a",
          },
        }}
      >
        <Box sx={{ display: "flex", alignItems: "flex-start", gap: 0.5 }}>
          {slot?.recipeID ? (
            <RecipeCardButton
              recipeId={slot.recipeID}
              sx={{
                fontWeight: 600,
                flexGrow: 1,
                "@media print": { color: "#1a1a1a" },
              }}
            >
              {slot.recipe?.recipeName ?? `Recipe ${slot.recipeID}`}
            </RecipeCardButton>
          ) : (
            <Typography
              variant="body2"
              color={slot ? "text.primary" : "text.secondary"}
              sx={{
                flexGrow: 1,
                fontWeight: slot ? 600 : 400,
                "@media print": slot ? {} : { display: "none" },
              }}
            >
              {slot ? "Custom meal" : "Nothing planned — tap to add"}
            </Typography>
          )}
          {slot && (
            <IconButton
              size="small"
              aria-label={`Nutrition for ${DAY_NAMES[day]} ${MEAL_TYPES[mt]}`}
              onClick={() =>
                setNutritionDialog({
                  kind: "meal",
                  slotId: slot.mealSlotID,
                  day,
                  mealType: mt,
                  recipeName: slot.recipe?.recipeName ?? null,
                })
              }
              sx={{
                flexShrink: 0,
                mt: -0.5,
                "@media print": { display: "none" },
              }}
            >
              <LocalFireDepartmentOutlinedIcon fontSize="small" />
            </IconButton>
          )}
          {slot && (
            <IconButton
              size="small"
              aria-label={`Edit ${DAY_NAMES[day]} ${MEAL_TYPES[mt]}`}
              onClick={openEditor}
              sx={{
                flexShrink: 0,
                mt: -0.5,
                mr: -0.5,
                "@media print": { display: "none" },
              }}
            >
              <EditOutlinedIcon fontSize="small" />
            </IconButton>
          )}
        </Box>
        {slot && (
          <Box sx={{ "@media print": { display: "none" } }}>
            <AllergyWarningChip warnings={slot.allergyWarnings} sx={{ mb: 0.5 }} />
          </Box>
        )}
        {slot?.replacementNote && (
          <Typography variant="caption" color="text.secondary">
            {slot.replacementNote}
          </Typography>
        )}
        {slot?.mealSlotItems && slot.mealSlotItems.length > 0 && (
          <Box sx={{ mt: 0.5 }}>
            {slot.mealSlotItems.map((it) => (
              <Chip
                key={it.mealSlotItemID}
                label={slotItemChipLabel(it)}
                size="small"
                sx={{ mr: 0.5, mb: 0.5 }}
              />
            ))}
          </Box>
        )}
      </Paper>
    );
  };

  if (planQuery.isLoading) return <CircularProgress />;
  if (planQuery.error)
    return <Alert severity="error">{(planQuery.error as Error).message}</Alert>;
  if (!planQuery.data) return <Alert severity="warning">Meal plan not found</Alert>;

  const plan = planQuery.data;

  return (
    <Box>
      <Paper
        sx={{
          p: 3,
          mb: 3,
          "@media print": {
            p: 0,
            mb: 1,
            boxShadow: "none",
            bgcolor: "#fff",
            color: "#1a1a1a",
            "& .MuiTypography-root": { color: "#1a1a1a" },
          },
        }}
      >
        <Box
          sx={{
            display: "flex",
            justifyContent: "space-between",
            alignItems: "flex-start",
            flexWrap: "wrap",
          }}
        >
          <Box>
            <Typography variant="h4" gutterBottom>
              {plan.planName}
            </Typography>
            <Typography variant="body1" color="text.secondary" gutterBottom>
              Week starting {fmtDate(plan.weekStartDate)} (
              {DAY_NAMES[plan.weekStartDayOfWeek]})
            </Typography>
          </Box>
          <Box
            sx={{
              display: "flex",
              flexDirection: { xs: "column", sm: "row" },
              gap: 1,
              justifyContent: { sm: "flex-end" },
              "@media print": { display: "none" },
            }}
          >
            <Button
              variant="outlined"
              startIcon={<ContentCopyIcon />}
              onClick={handleCopyLastWeek}
              disabled={copyLastWeekMutation.isPending}
              title="Duplicate last week's meals into this week"
            >
              {copyLastWeekMutation.isPending ? "Copying…" : "Copy Last Week"}
            </Button>
            <Button
              variant="outlined"
              startIcon={<PrintIcon />}
              onClick={() => window.print()}
              title="Print a fridge-door sheet of this week"
            >
              Print
            </Button>
            {aiAvailable && (
              <Button
                variant="outlined"
                startIcon={<AutoAwesomeIcon />}
                onClick={() => suggestMutation.mutate()}
                disabled={suggestMutation.isPending}
              >
                {suggestMutation.isPending ? "Thinking…" : "Suggest Meals"}
              </Button>
            )}
            <Button
              variant="contained"
              onClick={() => generateGroceryListMutation.mutate()}
              disabled={generateGroceryListMutation.isPending}
              title="Generates this week's grocery list — refreshing the plan's existing list if there is one; your manual additions are kept"
            >
              Create Grocery List
            </Button>
          </Box>
        </Box>
      </Paper>

      {(copyNotice || copyLastWeekMutation.error) && (
        <Box sx={{ mb: 3, "@media print": { display: "none" } }}>
          {copyNotice && (
            <Alert severity="success" onClose={() => setCopyNotice(null)}>
              {copyNotice}
            </Alert>
          )}
          {copyLastWeekMutation.error && (
            <Alert severity="error">
              {(copyLastWeekMutation.error as Error).message}
            </Alert>
          )}
        </Box>
      )}

      {(suggestions !== null || suggestMutation.error) && (
        <Paper sx={{ p: 3, mb: 3, "@media print": { display: "none" } }}>
          <Box
            sx={{
              display: "flex",
              justifyContent: "space-between",
              alignItems: "center",
            }}
          >
            <Typography variant="h5">Suggested for your week</Typography>
            <IconButton
              size="small"
              onClick={() => setSuggestions(null)}
              aria-label="Dismiss suggestions"
            >
              <CloseIcon />
            </IconButton>
          </Box>
          {suggestMutation.error && (
            <Alert severity="error" sx={{ mb: 2 }}>
              {(suggestMutation.error as Error).message}
            </Alert>
          )}
          {suggestions !== null &&
            suggestions.length === 0 &&
            !suggestMutation.error && (
              <Typography color="text.secondary">
                No suggestions — your week looks full.
              </Typography>
            )}
          <Box
            sx={{
              display: "grid",
              gridTemplateColumns: "repeat(auto-fill, minmax(260px, 1fr))",
              gap: 2,
              mt: 1,
            }}
          >
            {(suggestions ?? []).map((s) => (
              <Paper
                key={`${s.dayOfWeek}-${s.mealType}-${s.recipe.recipeID}`}
                variant="outlined"
                sx={{ p: 2 }}
              >
                <Typography variant="caption" color="text.secondary">
                  {DAY_NAMES[s.dayOfWeek] ?? `Day ${s.dayOfWeek}`} ·{" "}
                  {MEAL_TYPES[s.mealType] ?? `Meal ${s.mealType}`}
                </Typography>
                <Typography variant="subtitle1" sx={{ fontWeight: 600 }}>
                  <RecipeCardButton recipeId={s.recipe.recipeID}>
                    {s.recipe.recipeName}
                  </RecipeCardButton>
                </Typography>
                <Typography
                  variant="body2"
                  color="text.secondary"
                  sx={{ mb: 1 }}
                >
                  {s.reason}
                </Typography>
                {s.usesExpiringItems.length > 0 && (
                  <Box sx={{ display: "flex", flexWrap: "wrap", gap: 0.5, mb: 1 }}>
                    {s.usesExpiringItems.map((name) => (
                      <Chip
                        key={name}
                        label={`uses soon: ${name}`}
                        size="small"
                        color="warning"
                        variant="outlined"
                      />
                    ))}
                  </Box>
                )}
                {addedSuggestions.has(
                  `${s.dayOfWeek}-${s.mealType}-${s.recipe.recipeID}`
                ) ? (
                  <Chip
                    size="small"
                    color="success"
                    icon={<CheckIcon />}
                    label="Added to plan"
                  />
                ) : (
                  <Button
                    size="small"
                    variant="contained"
                    onClick={() => addSuggestionMutation.mutate(s)}
                    disabled={addSuggestionMutation.isPending}
                  >
                    Add to plan
                  </Button>
                )}
              </Paper>
            ))}
          </Box>
        </Paper>
      )}

      <Paper
        sx={{
          p: 3,
          mb: 3,
          overflowX: "auto",
          "@media print": {
            p: 0,
            mb: 0,
            overflowX: "visible",
            boxShadow: "none",
            bgcolor: "#fff",
            color: "#1a1a1a",
            // Ink discipline: every caption and label prints dark enough
            // to read on paper regardless of the app theme.
            "& .MuiTypography-root": { color: "#1a1a1a" },
          },
        }}
      >
        <Typography
          variant="h5"
          gutterBottom
          sx={{ "@media print": { display: "none" } }}
        >
          Weekly Grid
        </Typography>
        {isNarrow ? (
          <Box
            sx={{
              display: "flex",
              flexDirection: "column",
              gap: 2,
              // Paper is always wide enough for the grid layout — the
              // phone-stacked print would sprawl across pages.
              "@media print": { display: "none" },
            }}
          >
            {DAY_NAMES.map((name, day) => (
              <Paper key={name} variant="outlined" sx={{ p: 1.5 }}>
                <Box sx={{ display: "flex", alignItems: "center", gap: 0.25 }}>
                  <Typography
                    variant="subtitle2"
                    sx={{ fontWeight: 700 }}
                  >
                    {name}
                  </Typography>
                  <IconButton
                    size="small"
                    aria-label={`${name} nutrition`}
                    onClick={() => setNutritionDialog({ kind: "day", day })}
                    sx={{ p: 0.25, "@media print": { display: "none" } }}
                  >
                    <LocalFireDepartmentOutlinedIcon sx={{ fontSize: 16 }} />
                  </IconButton>
                </Box>
                <Typography
                  variant="caption"
                  color="text.secondary"
                  sx={{ display: "block", mb: 1 }}
                >
                  {dayHeaderLabel(plan, day)}
                </Typography>
                {MEAL_TYPE_IDS.map((mt) => (
                  <Box
                    key={mt}
                    sx={{
                      display: "flex",
                      alignItems: "flex-start",
                      gap: 1,
                      mb: 1,
                    }}
                  >
                    <Typography
                      variant="caption"
                      color="text.secondary"
                      sx={{ width: 64, pt: 1.5, flexShrink: 0 }}
                    >
                      {MEAL_TYPES[mt]}
                    </Typography>
                    {renderSlotCell(day, mt)}
                  </Box>
                ))}
              </Paper>
            ))}
          </Box>
        ) : null}
        {/* The wide grid always mounts: on narrow screens it stays hidden
            on glass but owns the print rendering, since paper is never
            phone-width. */}
        {(
          <Box
            sx={{
              display: isNarrow ? "none" : "grid",
              gridTemplateColumns: "repeat(4, minmax(140px, 1fr))",
              gap: 1,
              // Day labels need far less paper than meal cells.
              "@media print": {
                display: "grid",
                gap: 0.5,
                gridTemplateColumns: "72px repeat(3, 1fr)",
              },
            }}
          >
            <Box sx={{ fontWeight: 700 }}></Box>
            {MEAL_TYPE_IDS.map((mt) => (
              <Box key={mt} sx={{ textAlign: "center", fontWeight: 700 }}>
                {MEAL_TYPES[mt]}
              </Box>
            ))}

            {DAY_NAMES.map((name, day) => (
              <Fragment key={name}>
                <Box>
                  <Box sx={{ display: "flex", alignItems: "center", gap: 0.25 }}>
                    <Box sx={{ fontWeight: 700 }}>{DAY_NAMES[day]}</Box>
                    <IconButton
                      size="small"
                      aria-label={`${DAY_NAMES[day]} nutrition`}
                      onClick={() => setNutritionDialog({ kind: "day", day })}
                      sx={{ p: 0.25, "@media print": { display: "none" } }}
                    >
                      <LocalFireDepartmentOutlinedIcon sx={{ fontSize: 16 }} />
                    </IconButton>
                  </Box>
                  <Typography variant="caption" color="text.secondary">
                    {dayHeaderLabel(plan, day)}
                  </Typography>
                </Box>
                {MEAL_TYPE_IDS.map((mt) => renderSlotCell(day, mt))}
              </Fragment>
            ))}
          </Box>
        )}
      </Paper>

      <NutritionTotalsDialog
        open={nutritionDialog != null}
        onClose={() => setNutritionDialog(null)}
        title={
          nutritionDialog == null
            ? ""
            : nutritionDialog.kind === "meal"
              ? `${DAY_NAMES_FULL[nutritionDialog.day]} ${MEAL_TYPES[nutritionDialog.mealType]}`
              : `${DAY_NAMES_FULL[nutritionDialog.day]} — whole day`
        }
        subtitle={
          nutritionDialog?.kind === "meal"
            ? (nutritionDialog.recipeName ?? "Custom meal")
            : undefined
        }
        heading={nutritionDialog?.kind === "day" ? "Day nutrition" : "Meal nutrition"}
        caloriesCaption={
          nutritionDialog?.kind === "day" ? "across the whole day" : "for this meal"
        }
        nutrition={nutritionDialogQuery.data}
        isLoading={nutritionDialog != null && nutritionDialogQuery.isLoading}
        error={nutritionDialog != null ? (nutritionDialogQuery.error as Error | null) : null}
      />

      <Dialog
        open={slotDialog?.open === true}
        onClose={tryCloseSlotDialog}
        fullWidth
        maxWidth="sm"
      >
        {slotDialog && (
          <SlotDialog
            planId={planId}
            state={slotDialog}
            onDirtyChange={setSlotDirty}
            onClose={() => setSlotDialog(null)}
          />
        )}
      </Dialog>
      <ConfirmDialog
        open={discardConfirmOpen}
        title="Discard changes?"
        message="Your edits to this meal slot will be lost."
        confirmLabel="Discard"
        destructive
        onConfirm={() => {
          setDiscardConfirmOpen(false);
          setSlotDialog(null);
        }}
        onClose={() => setDiscardConfirmOpen(false)}
      />
      <ConfirmDialog
        open={copyConfirmOpen}
        title="Copy last week?"
        message={`This replaces the ${
          planQuery.data?.mealSlots?.length ?? 0
        } meal${
          (planQuery.data?.mealSlots?.length ?? 0) === 1 ? "" : "s"
        } currently planned this week with last week's. This cannot be undone.`}
        confirmLabel="Copy and replace"
        destructive
        busy={copyLastWeekMutation.isPending}
        onConfirm={() => copyLastWeekMutation.mutate()}
        onClose={() => setCopyConfirmOpen(false)}
      />
    </Box>
  );
}
