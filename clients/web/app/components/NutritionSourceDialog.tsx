"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import CircularProgress from "@mui/material/CircularProgress";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import DialogTitle from "@mui/material/DialogTitle";
import List from "@mui/material/List";
import ListItem from "@mui/material/ListItem";
import ListItemButton from "@mui/material/ListItemButton";
import ListItemText from "@mui/material/ListItemText";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import { api } from "@/lib/api";
import { Ingredient, Item } from "@/lib/types";
import IngredientNutritionEditDialog from "./IngredientNutritionEditDialog";

// NutritionSourceDialog is the guided popup of LEN-230 P3: when a member
// mints an ingredient the USDA archives can't nourish, this dialog offers
// the next-best thing at the moment of creation — pick a matching branded
// item and its nutrient panel copies onto the ingredient (every future
// recipe line resolves at the ingredient level), or skip and stay honest.
export default function NutritionSourceDialog({
  ingredient,
  open,
  onClose,
}: {
  ingredient: Ingredient | null;
  open: boolean;
  onClose: () => void;
}) {
  return (
    <Dialog open={open} onClose={onClose} fullWidth maxWidth="sm">
      {ingredient && <NutritionSourceBody ingredient={ingredient} onClose={onClose} />}
    </Dialog>
  );
}

// The body lives inside the Dialog subtree, which MUI unmounts on close —
// useState initializers therefore re-prime on every open, no reset effect.
function NutritionSourceBody({
  ingredient,
  onClose,
}: {
  ingredient: Ingredient;
  onClose: () => void;
}) {
  const [search, setSearch] = useState(ingredient.name);
  const [debounced, setDebounced] = useState(ingredient.name);
  const [attaching, setAttaching] = useState<number | null>(null);
  const [copied, setCopied] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  // Manual entry (LEN-234): the no-matches branch's last resort opens the
  // nutrient window; a successful save there closes this dialog too.
  const [manualOpen, setManualOpen] = useState(false);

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
      .then((n) => setCopied(n))
      .catch(() => setError("Could not copy the nutrition data — try again."))
      .finally(() => setAttaching(null));
  };

  return (
    <>
      <DialogTitle>Nutrition data for {ingredient.name}</DialogTitle>
      <DialogContent dividers>
        {copied !== null ? (
          <Alert severity="success" sx={{ mb: 1 }}>
            {copied > 0
              ? `${copied} nutrient value${copied === 1 ? "" : "s"} copied onto ${ingredient.name} — every recipe using it now counts them.`
              : `The item is now linked to ${ingredient.name}, but it carries no gram-based nutrition data to copy.`}
          </Alert>
        ) : (
          <>
            <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
              No nutrition data was found for this ingredient. If you have the
              product at home, pick it below — its nutrition facts will count
              for every recipe using this ingredient.
            </Typography>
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
                <Box sx={{ py: 3, textAlign: "center" }}>
                  <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                    No products match. You can add the product in Inventory first,
                    enter the nutrition facts yourself, or skip — the ingredient
                    simply won&apos;t contribute nutrition until data is linked.
                  </Typography>
                  <Button variant="outlined" size="small" onClick={() => setManualOpen(true)}>
                    Enter nutrition manually
                  </Button>
                </Box>
              ) : (
                <List dense disablePadding>
                  {(query.data ?? []).map((item) => (
                    <ListItem key={item.itemID} disablePadding>
                      <ListItemButton
                        onClick={() => pick(item)}
                        disabled={attaching !== null}
                      >
                        <ListItemText
                          primary={item.name}
                          secondary={[item.brand, item.upc12 ?? item.upc14]
                            .filter(Boolean)
                            .join(" · ") || undefined}
                        />
                        {attaching === item.itemID && <CircularProgress size={18} />}
                      </ListItemButton>
                    </ListItem>
                  ))}
                </List>
              )}
            </Box>
          </>
        )}
      </DialogContent>
      <IngredientNutritionEditDialog
        ingredient={ingredient}
        open={manualOpen}
        onClose={() => setManualOpen(false)}
        onSaved={onClose}
      />
      <DialogActions>
        {copied !== null ? (
          <Button onClick={onClose} variant="contained">
            Done
          </Button>
        ) : (
          <Button onClick={onClose}>Skip for now</Button>
        )}
      </DialogActions>
    </>
  );
}
