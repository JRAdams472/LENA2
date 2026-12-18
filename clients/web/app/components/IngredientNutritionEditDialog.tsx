"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Autocomplete from "@mui/material/Autocomplete";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import DialogTitle from "@mui/material/DialogTitle";
import IconButton from "@mui/material/IconButton";
import InputAdornment from "@mui/material/InputAdornment";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import DeleteIcon from "@mui/icons-material/Delete";
import { api } from "@/lib/api";
import { Ingredient, NutrientType } from "@/lib/types";
import ProductNutritionCopy from "./ProductNutritionCopy";

type Row = { key: number; nutrient: NutrientType | null; amount: string };

// IngredientNutritionEditDialog carries the two write paths for an existing
// ingredient's panel: copy-from-product (LEN-239 — gap-fill, never
// overwrites rows the ingredient already has) and the manual entry window
// of LEN-230 P4 — the last-resort path when neither USDA nor a branded
// product can nourish it. Manual replace-all semantics mirror the item
// sibling: saving rewrites the whole panel to exactly what the rows show.
export default function IngredientNutritionEditDialog({
  ingredient,
  open,
  onClose,
  onSaved,
  defaultMode = "copy",
}: {
  ingredient: Ingredient | null;
  open: boolean;
  onClose: () => void;
  onSaved?: () => void;
  // Copy-first by default: the product panel beats hand-typing whenever a
  // matching product exists. The creation popup passes "manual" — its
  // manual-entry button only appears once products demonstrably don't
  // match, so reopening a product search there would loop the user.
  defaultMode?: "copy" | "manual";
}) {
  return (
    <Dialog open={open} onClose={onClose} fullWidth maxWidth="sm">
      {ingredient && (
        <IngredientNutritionEditBody
          ingredient={ingredient}
          onClose={onClose}
          onSaved={onSaved}
          defaultMode={defaultMode}
        />
      )}
    </Dialog>
  );
}

function IngredientNutritionEditBody({
  ingredient,
  onClose,
  onSaved,
  defaultMode,
}: {
  ingredient: Ingredient;
  onClose: () => void;
  onSaved?: () => void;
  defaultMode: "copy" | "manual";
}) {
  const [rows, setRows] = useState<Row[]>([{ key: 0, nutrient: null, amount: "" }]);
  const [nextKey, setNextKey] = useState(1);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [mode, setMode] = useState<"copy" | "manual">(defaultMode);
  const [copied, setCopied] = useState<number | null>(null);

  const typesQuery = useQuery({
    queryKey: ["nutrient-types"],
    queryFn: () => api.getNutrientTypes(),
  });
  const nutrientTypes = typesQuery.data ?? [];

  const updateRow = (key: number, patch: Partial<Row>) =>
    setRows((rs) => rs.map((r) => (r.key === key ? { ...r, ...patch } : r)));

  const addRow = () => {
    setRows((rs) => [...rs, { key: nextKey, nutrient: null, amount: "" }]);
    setNextKey((k) => k + 1);
  };

  const save = () => {
    const entries: { nutrientId: number; amount: number }[] = [];
    const seen = new Set<number>();
    for (const r of rows) {
      if (!r.nutrient && r.amount.trim() === "") continue;
      if (!r.nutrient) {
        setError("Every row needs a nutrient — or remove the row.");
        return;
      }
      const amount = Number(r.amount);
      if (r.amount.trim() === "" || Number.isNaN(amount) || amount < 0) {
        setError(`Enter a non-negative amount for ${r.nutrient.nutrientName}.`);
        return;
      }
      if (seen.has(r.nutrient.nutrientId)) {
        setError(`${r.nutrient.nutrientName} appears twice — combine it into one row.`);
        return;
      }
      seen.add(r.nutrient.nutrientId);
      entries.push({ nutrientId: r.nutrient.nutrientId, amount });
    }
    setSaving(true);
    setError(null);
    api
      .setIngredientNutrients(ingredient.ingredientID, entries)
      .then(() => {
        onSaved?.();
        onClose();
      })
      .catch(() => setError("Could not save the nutrition data — try again."))
      .finally(() => setSaving(false));
  };

  return (
    <>
      <DialogTitle>Nutrition for {ingredient.name}</DialogTitle>
      <DialogContent dividers>
        {mode === "copy" ? (
          copied === null && (
            <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
              Pick the product you actually buy — its per-100 g nutrition
              facts copy onto this ingredient. Nutrients the ingredient
              already has are not overwritten; switch to manual entry to
              correct those.
            </Typography>
          )
        ) : (
          <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
            Amounts are per 100 g, straight from the package label or a trusted
            reference. Saving replaces the whole panel with exactly these rows.
            Weight-based recipe lines count these values immediately; count and
            volume lines (pieces, cups) stay honestly unmeasured until portion
            data exists for the ingredient.
          </Typography>
        )}
        {error && (
          <Alert severity="error" sx={{ mb: 1 }}>
            {error}
          </Alert>
        )}
        {mode === "copy" ? (
          <ProductNutritionCopy
            ingredient={ingredient}
            onCopied={(n) => {
              setCopied(n);
              onSaved?.();
            }}
          />
        ) : (
          <>
        {rows.map((row) => (
          <Box key={row.key} sx={{ display: "flex", gap: 1, mb: 1, alignItems: "center" }}>
            <Autocomplete
              size="small"
              sx={{ flex: 1 }}
              options={nutrientTypes.filter(
                (nt) => !rows.some((r) => r.key !== row.key && r.nutrient?.nutrientId === nt.nutrientId)
              )}
              getOptionLabel={(nt) => nt.nutrientName}
              value={row.nutrient}
              onChange={(_, v) => updateRow(row.key, { nutrient: v })}
              loading={typesQuery.isLoading}
              renderInput={(params) => <TextField {...params} label="Nutrient" />}
            />
            <TextField
              size="small"
              label="Amount"
              value={row.amount}
              onChange={(e) => updateRow(row.key, { amount: e.target.value })}
              sx={{ width: 140 }}
              slotProps={{
                input: {
                  endAdornment: row.nutrient ? (
                    <InputAdornment position="end">{row.nutrient.unitOfMeasure}</InputAdornment>
                  ) : undefined,
                },
                htmlInput: { inputMode: "decimal" },
              }}
            />
            <IconButton
              aria-label="Remove nutrient row"
              onClick={() => setRows((rs) => rs.filter((r) => r.key !== row.key))}
              disabled={rows.length === 1}
            >
              <DeleteIcon />
            </IconButton>
          </Box>
        ))}
        <Button onClick={addRow} size="small">
          Add nutrient
        </Button>
          </>
        )}
      </DialogContent>
      <DialogActions>
        {copied === null && (
          <Button onClick={() => setMode((m) => (m === "copy" ? "manual" : "copy"))} disabled={saving}>
            {mode === "copy" ? "Enter manually instead" : "Copy from a product instead"}
          </Button>
        )}
        <Box sx={{ flex: 1 }} />
        {copied !== null ? (
          <Button onClick={onClose} variant="contained">
            Done
          </Button>
        ) : (
          <>
            <Button onClick={onClose} disabled={saving}>
              Cancel
            </Button>
            {mode === "manual" && (
              <Button onClick={save} variant="contained" disabled={saving}>
                Save nutrition
              </Button>
            )}
          </>
        )}
      </DialogActions>
    </>
  );
}
