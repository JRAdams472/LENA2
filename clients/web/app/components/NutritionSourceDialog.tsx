"use client";

import { useState } from "react";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import DialogTitle from "@mui/material/DialogTitle";
import Typography from "@mui/material/Typography";
import { Ingredient } from "@/lib/types";
import IngredientNutritionEditDialog from "./IngredientNutritionEditDialog";
import ProductNutritionCopy from "./ProductNutritionCopy";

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
  const [copied, setCopied] = useState<number | null>(null);
  // Manual entry (LEN-234): the no-matches branch's last resort opens the
  // nutrient window; a successful save there closes this dialog too.
  const [manualOpen, setManualOpen] = useState(false);

  return (
    <>
      <DialogTitle>Nutrition data for {ingredient.name}</DialogTitle>
      <DialogContent dividers>
        {copied === null && (
          <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
            No nutrition data was found for this ingredient. If you have the
            product at home, pick it below — its nutrition facts will count
            for every recipe using this ingredient.
          </Typography>
        )}
        <ProductNutritionCopy
          ingredient={ingredient}
          onCopied={setCopied}
          emptyContent={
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
          }
        />
      </DialogContent>
      <IngredientNutritionEditDialog
        ingredient={ingredient}
        open={manualOpen}
        onClose={() => setManualOpen(false)}
        onSaved={onClose}
        defaultMode="manual"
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
