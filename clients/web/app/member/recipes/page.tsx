"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Checkbox from "@mui/material/Checkbox";
import CircularProgress from "@mui/material/CircularProgress";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import DialogContentText from "@mui/material/DialogContentText";
import DialogTitle from "@mui/material/DialogTitle";
import FormControl from "@mui/material/FormControl";
import FormControlLabel from "@mui/material/FormControlLabel";
import InputLabel from "@mui/material/InputLabel";
import ListItemText from "@mui/material/ListItemText";
import MenuItem from "@mui/material/MenuItem";
import OutlinedInput from "@mui/material/OutlinedInput";
import Select from "@mui/material/Select";
import Switch from "@mui/material/Switch";
import AutoAwesomeIcon from "@mui/icons-material/AutoAwesome";
import TextField from "@mui/material/TextField";
import Link from "next/link";
import * as aiSuggest from "@/lib/ai/suggest";
import { useLocalEngineReady } from "@/lib/ai/engineStore";
import { api, asEntity, ApiError } from "@/lib/api";
import DataTable from "@/app/components/DataTable";
import FavoriteToggle from "@/app/components/FavoriteToggle";
import ConfirmDialog from "@/app/components/ConfirmDialog";
import CrudDialog, { FieldDef } from "@/app/components/CrudDialog";
import RecipeCardDialog, { RecipeCardButton } from "@/app/components/RecipeCardDialog";
import { AllergyWarningChip } from "@/app/components/AllergyWarning";
import { CocktailSuggestion, Recipe } from "@/lib/types";
import { useMe } from "@/app/auth/useMe";
import { isOfDrinkingAge } from "@/lib/age";
import AlcoholGateHint from "./AlcoholGateHint";
import Chip from "@mui/material/Chip";

function toRow(recipe: Recipe) {
  return {
    recipeID: recipe.recipeID,
    householdId: recipe.householdId,
    status: recipe.status,
    recipeName: recipe.recipeName,
    description: recipe.description,
    prepTimeMinutes: recipe.prepTimeMinutes,
    cookTimeMinutes: recipe.cookTimeMinutes,
    totalTime:
      recipe.prepTimeMinutes == null && recipe.cookTimeMinutes == null
        ? null
        : (recipe.prepTimeMinutes ?? 0) + (recipe.cookTimeMinutes ?? 0),
    isActive: recipe.isActive,
    isFavorite: recipe.isFavorite,
    allergyWarnings: recipe.allergyWarnings,
  };
}

type RecipeRow = ReturnType<typeof toRow>;

// Server-side sort: the GraphQL keys are "name" and "totalTime" — the
// serverSort handler maps the recipeName column key to "name".
const recipeTableFields: FieldDef<RecipeRow>[] = [
  { key: "recipeName", label: "Name", sortable: true },
  { key: "description", label: "Description", sortable: false },
  {
    key: "allergyWarnings",
    label: "Warnings",
    sortable: false,
    render: (row) => <AllergyWarningChip warnings={row.allergyWarnings} />,
  },
  {
    key: "prepTimeMinutes",
    label: "Prep Time",
    sortable: false,
    // type drives the dialog input; render drives the table cell.
    type: "number",
    render: (r) => (r.prepTimeMinutes == null ? "—" : `${r.prepTimeMinutes} min`),
  },
  {
    key: "cookTimeMinutes",
    label: "Cook Time",
    type: "number",
    sortable: false,
    render: (r) => (r.cookTimeMinutes == null ? "—" : `${r.cookTimeMinutes} min`),
  },
  {
    key: "totalTime",
    label: "Total Time",
    type: "number",
    sortable: true,
    render: (r) => (r.totalTime == null ? "—" : `${r.totalTime} min`),
  },
  { key: "isActive", label: "Active", type: "boolean", sortable: false },
];

// Dialog fields: only what CreateRecipeInput actually accepts. The table
// fields can't be reused — allergyWarnings is computed server-side and
// isActive isn't part of the recipe input, so both rendered as dead,
// un-writable controls. Favorite isn't here either: it flips instantly
// from the row's star toggle, never through a form.
const recipeFields: FieldDef<Recipe>[] = [
  { key: "recipeName", label: "Name" },
  { key: "description", label: "Description" },
  { key: "prepTimeMinutes", label: "Prep Time", type: "number" },
  { key: "cookTimeMinutes", label: "Cook Time", type: "number" },
  { key: "servings", label: "Servings", type: "number" },
];

export default function RecipesPage() {
  const { isAdmin, me } = useMe();
  const queryClient = useQueryClient();
  const [dialogOpen, setDialogOpen] = useState(false);
  const [dialogData, setDialogData] = useState<Record<string, unknown>>({});
  const [deleteTarget, setDeleteTarget] = useState<Record<string, unknown> | null>(null);
  const [isCreate, setIsCreate] = useState(false);
  const [saveNotice, setSaveNotice] = useState<string | null>(null);
  const [pageNumber, setPageNumber] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const [previewId, setPreviewId] = useState<number | null>(null);
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [isFavorite, setIsFavorite] = useState(false);
  const [householdOnly, setHouseholdOnly] = useState(false);
  const [semantic, setSemantic] = useState(false);
  const [categoryIds, setCategoryIds] = useState<number[]>([]);
  // Server-side sort state — null keeps engagement-ranked order.
  const [sort, setSort] = useState<{ key: string; desc: boolean } | null>(null);

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<string | null>(null);
  const [uploadSuccess, setUploadSuccess] = useState<string | null>(null);
  const [uploadImportId, setUploadImportId] = useState<number | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedSearch(search);
      const term = search.trim();
      if (term) void api.recordSearch("recipe", term);
    }, 300);
    return () => clearTimeout(timer);
  }, [search]);

  useEffect(() => {
    // eslint-disable-next-line @eslint-react/set-state-in-effect
    setPageNumber(1);
  }, [debouncedSearch, isFavorite, semantic, categoryIds, householdOnly]);

  const groupsQuery = useQuery({
    queryKey: ["recipe-category-groups"],
    queryFn: api.getRecipeCategoryGroups,
    staleTime: 60_000,
  });

  const localAIReady = useLocalEngineReady();
  const aiQuery = useQuery({
    queryKey: ["aiAvailable"],
    queryFn: () => api.getAIAvailable(),
    staleTime: 5 * 60 * 1000,
  });

  const semanticQuery = useQuery({
    queryKey: ["semanticSearchAvailable"],
    queryFn: () => api.getSemanticSearchAvailable(),
    staleTime: 5 * 60 * 1000,
  });
  const scanImportQuery = useQuery({
    queryKey: ["recipeScanImportAvailable"],
    queryFn: () => api.getRecipeScanImportAvailable(),
    staleTime: 5 * 60 * 1000,
  });
  const semanticAvailable = semanticQuery.data === true;
  const scanImportAvailable = scanImportQuery.data === true;
  const semanticIdle = semantic && debouncedSearch.trim() === "";

  const [cocktailsOpen, setCocktailsOpen] = useState(false);
  const [inStockOnly, setInStockOnly] = useState(false);
  const cocktailMutation = useMutation({
    mutationFn: (stockOnly: boolean) => aiSuggest.suggestCocktails(stockOnly),
  });
  const aiAvailable = aiQuery.data === true || localAIReady;
  const canSuggestCocktails =
    aiAvailable && isOfDrinkingAge(me?.birthdate);

  const listQuery = useQuery({
    queryKey: ["recipes", pageNumber, pageSize, debouncedSearch, isFavorite, semantic, categoryIds, sort, householdOnly],
    queryFn: () =>
      api.getRecipesPaged(pageNumber, pageSize, debouncedSearch, isFavorite, categoryIds, semantic ? "semantic" : "keyword", undefined, sort ?? undefined, householdOnly),
    placeholderData: (prev) => prev,
    // With semantic on and nothing typed yet there's no query to embed —
    // the hint below replaces the list instead.
    enabled: !semanticIdle,
  });



  const createMutation = useMutation({
    mutationFn: (row: Record<string, unknown>) =>
      api.createRecipe(asEntity(row)),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["recipes"] }),
  });

  const updateMutation = useMutation({
    mutationFn: (row: Record<string, unknown>) =>
      api.updateRecipe(row.recipeID as number, asEntity(row)),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["recipes"] }),
  });

  const setFavoriteMutation = useMutation({
    mutationFn: ({ id, isFavorite }: { id: number; isFavorite: boolean }) =>
      api.setRecipeFavorite(id, isFavorite),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["recipes"] }),
  });

  const deleteMutation = useMutation({
    mutationFn: (row: Record<string, unknown>) =>
      api.deleteRecipe(row.recipeID as number),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["recipes"] }),
  });

  const fileToBase64 = (file: File): Promise<string> =>
    new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(reader.result as string);
      reader.onerror = reject;
      reader.readAsDataURL(file);
    });

  const handleUploadClick = () => {
    if (!scanImportAvailable) return;
    setUploadError(null);
    setUploadSuccess(null);
    setUploadOpen(true);
  };

  const handleUploadFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    setUploadFile(e.target.files?.[0] ?? null);
    setUploadError(null);
  };

  const handleUpload = async () => {
    if (!uploadFile) return;
    setUploading(true);
    setUploadError(null);
    setUploadSuccess(null);
    setUploadImportId(null);
    try {
      const fileBase64 = await fileToBase64(uploadFile);
      const imported = await api.submitRecipeScan(fileBase64);
      setUploadImportId(imported.recipeImportID);
      setUploadSuccess(`Saved ${uploadFile.name} and enqueued import ${imported.recipeImportID} for OCR processing.`);
      setUploadFile(null);
      if (fileInputRef.current) {
        fileInputRef.current.value = "";
      }
      setUploadOpen(false);
    } catch (e) {
      const msg = e instanceof ApiError ? e.message : "Failed to upload recipe scan";
      setUploadError(msg);
    } finally {
      setUploading(false);
    }
  };

  const handleCreate = () => {
    createMutation.reset();
    updateMutation.reset();
    setSaveNotice(null);
    setIsCreate(true);
    setDialogData({});
    setDialogOpen(true);
  };

  const handleEdit = (row: RecipeRow) => {
    const full = listQuery.data?.items.find((r) => r.recipeID === row.recipeID);
    if (!full) return;
    createMutation.reset();
    updateMutation.reset();
    setSaveNotice(null);
    setIsCreate(false);
    setDialogData({ ...full });
    setDialogOpen(true);
  };

  const handleDelete = (row: Record<string, unknown>) => {
    setDeleteTarget(row);
  };

  const handleConfirmDelete = () => {
    if (deleteTarget) deleteMutation.mutate(deleteTarget);
    setDeleteTarget(null);
  };

  // Deep link from elsewhere (e.g. the meal-slot editor's "Create New
  // Recipe"): ?create=1 opens the create dialog on arrival. Read from
  // window.location rather than useSearchParams so the page doesn't need
  // a Suspense boundary around the search-param read.
  useEffect(() => {
    if (new URLSearchParams(window.location.search).get("create") === "1") {
      handleCreate();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleSave = async (values: Record<string, unknown>) => {
    try {
      if (isCreate) {
        await createMutation.mutateAsync(values);
      } else {
        await updateMutation.mutateAsync(values);
      }
      setDialogOpen(false);
    } catch {
      // create/update mutation state carries the error into the dialog.
    }
  };

  // Name/description cells open the shared recipe card detail view.
  const previewLink = (key: "recipeName" | "description") => (row: RecipeRow) => {
    const text = row[key];
    if (!text) return "—";
    return (
      <Box component="span" sx={{ display: "inline-flex", alignItems: "center", gap: 0.5 }}>
        <Button
          variant="text"
          size="small"
          onClick={() => setPreviewId(row.recipeID)}
          sx={{
            p: 0,
            minWidth: 0,
            justifyContent: "flex-start",
            textAlign: "left",
            textTransform: "none",
          }}
        >
          {text}
        </Button>
        {key === "recipeName" && row.householdId != null && (
          <Chip
            size="small"
            color={row.status === "pending" ? "warning" : "default"}
            label={row.status === "pending" ? "Pending" : "Private"}
            data-testid="visibility-badge"
          />
        )}
      </Box>
    );
  };
  const tableFields: FieldDef<RecipeRow>[] = [
    ...recipeTableFields.map((f) =>
      f.key === "recipeName" || f.key === "description"
        ? { ...f, render: previewLink(f.key) }
        : f
    ),
    {
      key: "isFavorite",
      label: "Favorite",
      sortable: false,
      render: (row) => (
        <FavoriteToggle
          favorite={row.isFavorite}
          pending={setFavoriteMutation.isPending}
          onToggle={(fav) =>
            setFavoriteMutation.mutate({ id: row.recipeID, isFavorite: fav })
          }
        />
      ),
    },
  ];

  // Write affordances follow the backend permission matrix (LEN-252):
  // admins write everything; members write only their household's own
  // recipes, never while pending review. Visibility already guarantees a
  // household recipe in the list belongs to the caller's household.
  const rowWritable = (row: RecipeRow) =>
    isAdmin || (row.householdId != null && row.status !== "pending");

  const extraActions = (row: Record<string, unknown>) => {
    if (!rowWritable(row as RecipeRow)) return null;
    return (
      <>
        <Button size="small" onClick={() => handleEdit(row as RecipeRow)}>
          Details
        </Button>
        <Button
          size="small"
          component={Link}
          href={`/member/recipes/${row.recipeID as number}`}
        >
          Manage
        </Button>
      </>
    );
  };

  return (
    <Box>
      {uploadSuccess && (
        <Alert severity="success" sx={{ mb: 2 }} onClose={() => setUploadSuccess(null)}>
          {uploadSuccess}{" "}
          {uploadImportId !== null && (
            <Link href={`/member/recipes/pending/${uploadImportId}`}>Review import</Link>
          )}
        </Alert>
      )}
      <Box
        sx={{
          display: "flex",
          gap: 2,
          alignItems: "center",
          flexWrap: "wrap",
          mb: 2,
        }}
      >
        <TextField
          size="small"
          label="Search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          sx={{ minWidth: 200, flexGrow: { xs: 1, sm: 0 } }}
        />
        <FormControlLabel
          control={
            <Switch
              checked={isFavorite}
              onChange={(e) => setIsFavorite(e.target.checked)}
            />
          }
          label="Favorites"
        />
        <FormControlLabel
          control={
            <Switch
              checked={householdOnly}
              onChange={(e) => setHouseholdOnly(e.target.checked)}
            />
          }
          label="Household"
        />
        {semanticAvailable && (
          <FormControlLabel
            control={
              <Switch
                checked={semantic}
                onChange={(e) => setSemantic(e.target.checked)}
              />
            }
            label={
              <Box component="span" sx={{ display: "inline-flex", alignItems: "center", gap: 0.5 }}>
                <AutoAwesomeIcon fontSize="small" />
                Semantic
              </Box>
            }
          />
        )}
        {(groupsQuery.data ?? []).map((g) => (
          <FormControl key={g.categoryGroupID} size="small" sx={{ minWidth: 140 }}>
            <InputLabel id={`cat-group-${g.categoryGroupID}`}>{g.groupName}</InputLabel>
            <Select
              labelId={`cat-group-${g.categoryGroupID}`}
              multiple
              value={categoryIds.filter((id) =>
                g.categories.some((c) => c.categoryID === id)
              )}
              onChange={(e) => {
                const picked = (e.target.value as number[]).map(Number);
                const groupIds = new Set(g.categories.map((c) => c.categoryID));
                setCategoryIds((prev) => [
                  ...prev.filter((id) => !groupIds.has(id)),
                  ...(g.exclusive ? picked.slice(-1) : picked),
                ]);
              }}
              input={<OutlinedInput label={g.groupName} />}
              renderValue={(selected) =>
                selected
                  .map((id) => g.categories.find((c) => c.categoryID === id)?.categoryName)
                  .filter(Boolean)
                  .join(", ")
              }
            >
              {g.categories.map((c) => (
                <MenuItem key={c.categoryID} value={c.categoryID}>
                  <Checkbox checked={categoryIds.includes(c.categoryID)} />
                  <ListItemText primary={c.categoryName} />
                </MenuItem>
              ))}
            </Select>
          </FormControl>
        ))}
        {isAdmin && scanImportAvailable && (
          <Button variant="outlined" onClick={handleUploadClick}>
            Upload Recipe Scan
          </Button>
        )}
        {canSuggestCocktails && (
          <Button
            variant="outlined"
            onClick={() => {
              setCocktailsOpen(true);
              cocktailMutation.mutate(inStockOnly);
            }}
          >
            Cocktail ideas
          </Button>
        )}
        {aiAvailable && !isOfDrinkingAge(me?.birthdate) && (
          <AlcoholGateHint />
        )}
      </Box>
      {saveNotice && (
        <Alert severity="warning" onClose={() => setSaveNotice(null)} sx={{ mb: 2 }}>
          {saveNotice}
        </Alert>
      )}
      {semanticIdle ? (
        <Alert severity="info" icon={<AutoAwesomeIcon />}>
          Describe what you&apos;re in the mood for — semantic search matches
          recipes by meaning, not just the name.
        </Alert>
      ) : (
      <DataTable
        title="Recipes"
        rows={(listQuery.data?.items ?? []).map(toRow)}
        isLoading={listQuery.isLoading}
        error={(listQuery.error ?? deleteMutation.error) as Error | null}
        onCreate={handleCreate}
        onDelete={handleDelete}
        rowDeletable={(row) => rowWritable(row as RecipeRow)}
        extraActions={extraActions}
        fields={tableFields}
        serverSort={(key, desc) => {
          // recipeName is the row's display key; the API sort key is "name".
          setSort({ key: key === "recipeName" ? "name" : key, desc });
          setPageNumber(1);
        }}
        pagination={
          listQuery.data
            ? {
                pageNumber,
                pageSize,
                totalCount: listQuery.data.totalCount,
                totalPages: listQuery.data.totalPages,
                onPageChange: setPageNumber,
                onPageSizeChange: (size) => { setPageSize(size); setPageNumber(1); },
              }
            : undefined
        }
      />
      )}
      <RecipeCardDialog
        recipeId={previewId}
        onClose={() => setPreviewId(null)}
      />
      <CrudDialog
        open={dialogOpen}
        // "Details" is the metadata-only edit (name/times/servings) — the
        // row's Manage action is where ingredients and steps change.
        title={isCreate ? "Create Recipe" : "Recipe Details"}
        fields={recipeFields}
        values={dialogData}
        error={createMutation.error ?? updateMutation.error}
        saving={createMutation.isPending || updateMutation.isPending}
        onClose={() => setDialogOpen(false)}
        onSave={handleSave}
      />
      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Recipe"
        message="Delete this recipe? Its ingredients and steps will be lost. This cannot be undone."
        confirmLabel="Delete"
        destructive
        busy={deleteMutation.isPending}
        onConfirm={handleConfirmDelete}
        onClose={() => setDeleteTarget(null)}
      />
      <Dialog open={uploadOpen} onClose={() => setUploadOpen(false)} fullWidth maxWidth="sm">
        <DialogTitle>Upload Recipe Scan</DialogTitle>
        <DialogContent>
          <DialogContentText sx={{ mb: 2 }}>
            Choose a PNG, JPG, or PDF recipe scan. The file is written to the
            import inbox for the admin CLI pipeline (ocrimport).
          </DialogContentText>
          {uploadError && (
            <Alert severity="error" sx={{ mb: 2 }} onClose={() => setUploadError(null)}>
              {uploadError}
            </Alert>
          )}
          <Button
            variant="outlined"
            component="label"
            disabled={uploading}
          >
            Choose File{" "}
            <input
              ref={fileInputRef}
              type="file"
              accept=".png,.jpg,.jpeg,.pdf"
              hidden
              onChange={handleUploadFileChange}
            />
          </Button>
          {uploadFile && (
            <Box sx={{ mt: 2 }}>
              Selected: <strong>{uploadFile.name}</strong>
            </Box>
          )}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setUploadOpen(false)} disabled={uploading}>
            Cancel
          </Button>
          <Button
            variant="contained"
            onClick={handleUpload}
            disabled={!uploadFile || uploading}
            startIcon={uploading ? <CircularProgress size={16} /> : null}
          >
            {uploading ? "Uploading..." : "Upload"}
          </Button>
        </DialogActions>
      </Dialog>
      <Dialog open={cocktailsOpen} onClose={() => setCocktailsOpen(false)} fullWidth maxWidth="sm">
        <DialogTitle>Cocktail ideas</DialogTitle>
        <DialogContent>
          <FormControlLabel
            control={
              <Switch
                checked={inStockOnly}
                onChange={(e) => {
                  setInStockOnly(e.target.checked);
                  cocktailMutation.mutate(e.target.checked);
                }}
              />
            }
            label="Only what I can make from my pantry"
          />
          {cocktailMutation.isPending && <CircularProgress size={24} sx={{ mt: 1 }} />}
          {cocktailMutation.error && (
            <Alert severity="error" sx={{ mt: 1 }}>
              {(cocktailMutation.error as Error).message}
            </Alert>
          )}
          {cocktailMutation.data?.length === 0 && !cocktailMutation.isPending && (
            <DialogContentText sx={{ mt: 1 }}>
              No cocktail recipes in the catalog yet — tag some with the
              Cocktail dish type.
            </DialogContentText>
          )}
          {(cocktailMutation.data ?? []).map((c: CocktailSuggestion) => (
            <Box key={c.recipe.recipeID} sx={{ mt: 1.5 }}>
              <Box sx={{ display: "flex", alignItems: "center", gap: 1 }}>
                <RecipeCardButton recipeId={c.recipe.recipeID}>
                  {c.recipe.recipeName}
                </RecipeCardButton>
                {c.missingIngredients.length === 0 && (
                  <Chip size="small" color="success" label="In stock" />
                )}
              </Box>
              <DialogContentText variant="body2">{c.reason}</DialogContentText>
              {c.missingIngredients.length > 0 && (
                <DialogContentText variant="caption">
                  Missing: {c.missingIngredients.join(", ")}
                </DialogContentText>
              )}
            </Box>
          ))}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setCocktailsOpen(false)}>Close</Button>
        </DialogActions>
      </Dialog>
    </Box>
  );
}
