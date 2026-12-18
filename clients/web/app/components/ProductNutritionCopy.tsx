"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import CircularProgress from "@mui/material/CircularProgress";
import List from "@mui/material/List";
import ListItem from "@mui/material/ListItem";
import ListItemButton from "@mui/material/ListItemButton";
import ListItemText from "@mui/material/ListItemText";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import { api } from "@/lib/api";
import { Ingredient, Item } from "@/lib/types";

// ProductNutritionCopy is the shared product-pick copy flow of LEN-230 P3:
// search the household's catalog items, pick one, and its per-100g nutrient
// panel copies onto the ingredient (LEN-239 generalizes it beyond the
// creation popup). Copy semantics are gap-fill — the backend never
// overwrites nutrient rows the ingredient already carries. The success
// alert replaces the picker; parents track completion via onCopied to
// adjust their own actions (Skip -> Done, etc.).
export default function ProductNutritionCopy({
  ingredient,
  emptyContent,
  onCopied,
}: {
  ingredient: Ingredient;
  // Rendered when no products match the search — parents supply the
  // guidance (and any manual-entry escape hatch) appropriate to context.
  emptyContent?: React.ReactNode;
  onCopied?: (copied: number) => void;
}) {
  const [search, setSearch] = useState(ingredient.name);
  const [debounced, setDebounced] = useState(ingredient.name);
  const [attaching, setAttaching] = useState<number | null>(null);
  const [copied, setCopied] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    const t = setTimeout(() => setDebounced(search), 300);
    return () => clearTimeout(t);
  }, [search]);

  const query = useQuery({
    queryKey: ["nutrition-source-items", debounced],
    queryFn: () => api.searchItems(debounced, undefined, 20),
    enabled: debounced.trim() !== "",
  });

  const pick = (item: Item) => {
    setAttaching(item.itemID);
    setError(null);
    api
      .attachIngredientNutrition(item.itemID, ingredient.ingredientID)
      .then((n) => {
        setCopied(n);
        onCopied?.(n);
      })
      .catch(() => setError("Could not copy the nutrition data — try again."))
      .finally(() => setAttaching(null));
  };

  if (copied !== null) {
    return (
      <Alert severity="success" sx={{ mb: 1 }}>
        {copied > 0
          ? `${copied} nutrient value${copied === 1 ? "" : "s"} copied onto ${ingredient.name} — every recipe using it now counts them.`
          : `The item is now linked to ${ingredient.name}, but it carries no gram-based nutrition data to copy.`}
      </Alert>
    );
  }

  return (
    <>
      <TextField
        label="Search your products"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        size="small"
        fullWidth
        margin="dense"
      />
      {error && (
        <Alert severity="error" sx={{ mt: 1 }}>
          {error}
        </Alert>
      )}
      <Box sx={{ minHeight: 120, mt: 1 }}>
        {query.isLoading ? (
          <Box sx={{ display: "flex", justifyContent: "center", py: 4 }}>
            <CircularProgress size={28} />
          </Box>
        ) : (query.data ?? []).length === 0 ? (
          emptyContent ?? (
            <Typography variant="body2" color="text.secondary" sx={{ py: 3, textAlign: "center" }}>
              No products match.
            </Typography>
          )
        ) : (
          <List dense disablePadding>
            {(query.data ?? []).map((item) => (
              <ListItem key={item.itemID} disablePadding>
                <ListItemButton onClick={() => pick(item)} disabled={attaching !== null}>
                  <ListItemText
                    primary={item.name}
                    secondary={
                      [item.brand, item.upc12 ?? item.upc14].filter(Boolean).join(" · ") ||
                      undefined
                    }
                  />
                  {attaching === item.itemID && <CircularProgress size={18} />}
                </ListItemButton>
              </ListItem>
            ))}
          </List>
        )}
      </Box>
    </>
  );
}
