"use client";

import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Chip from "@mui/material/Chip";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import Divider from "@mui/material/Divider";
import IconButton from "@mui/material/IconButton";
import List from "@mui/material/List";
import ListItem from "@mui/material/ListItem";
import ListItemText from "@mui/material/ListItemText";
import Skeleton from "@mui/material/Skeleton";
import Typography from "@mui/material/Typography";
import useMediaQuery from "@mui/material/useMediaQuery";
import { alpha, useTheme } from "@mui/material/styles";
import type { SxProps, Theme } from "@mui/material/styles";
import AccessTimeIcon from "@mui/icons-material/AccessTime";
import CloseIcon from "@mui/icons-material/Close";
import LocalFireDepartmentIcon from "@mui/icons-material/LocalFireDepartment";
import RestaurantIcon from "@mui/icons-material/Restaurant";
import { api } from "@/lib/api";
import { recipeLineText } from "@/lib/format";
import { Recipe, RecipeItem } from "@/lib/types";
import { AllergenFlagsLine, AllergyWarningsAlert } from "@/app/components/AllergyWarning";
import {
  formatNutrientAmount as formatAmount,
  nutrientNamed,
  NutritionTotalsPanel,
} from "@/app/components/NutritionTotalsDialog";

function totalTime(recipe: Recipe): number | null {
  if (recipe.prepTimeMinutes == null && recipe.cookTimeMinutes == null) return null;
  return (recipe.prepTimeMinutes ?? 0) + (recipe.cookTimeMinutes ?? 0);
}

function timeCaption(recipe: Recipe): string {
  const parts: string[] = [];
  if (recipe.prepTimeMinutes != null) parts.push(`${recipe.prepTimeMinutes} prep`);
  if (recipe.cookTimeMinutes != null) parts.push(`${recipe.cookTimeMinutes} cook`);
  return parts.length > 0 ? parts.join(" + ") : "Timing not specified";
}

function recipeItemKey(item: RecipeItem): string {
  return [
    item.recipeItemID ?? 0,
    item.itemID ?? 0,
    item.ingredientID ?? 0,
    item.displayOrder ?? 0,
    recipeLineText(item),
  ].join(":");
}

function dietaryCategories(recipe: Recipe) {
  return (recipe.categories ?? []).filter((c) => {
    const group = c.group.groupName.toLowerCase();
    return (
      group === "dietary" ||
      /vegetarian|vegan|gluten.free|dairy.free|low.calorie/i.test(c.categoryName)
    );
  });
}

function cuisineCategory(recipe: Recipe) {
  return (recipe.categories ?? []).find(
    (c) => c.group.groupName.toLowerCase() === "cuisine"
  );
}

function MetaStat({
  icon,
  label,
  value,
  caption,
}: {
  icon: ReactNode;
  label: string;
  value: ReactNode;
  caption?: string;
}) {
  const theme = useTheme();
  return (
    <Box
      sx={{
        bgcolor: "background.paper",
        p: 2,
        display: "flex",
        gap: 1.5,
        minWidth: 0,
      }}
    >
      <Box
        sx={{
          width: 36,
          height: 36,
          borderRadius: 2,
          flexShrink: 0,
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          color: "primary.main",
          bgcolor: alpha(theme.palette.primary.main, theme.palette.mode === "dark" ? 0.18 : 0.1),
        }}
      >
        {icon}
      </Box>
      <Box sx={{ minWidth: 0 }}>
        <Typography variant="caption" color="text.secondary" sx={{ display: "block" }}>
          {label}
        </Typography>
        <Typography variant="subtitle1" sx={{ fontWeight: 700, lineHeight: 1.3 }}>
          {value}
        </Typography>
        {caption && (
          <Typography variant="caption" color="text.secondary" sx={{ display: "block" }}>
            {caption}
          </Typography>
        )}
      </Box>
    </Box>
  );
}

function RecipeCardSkeleton() {
  return (
    <Box sx={{ p: 3 }}>
      <Skeleton variant="text" width="58%" height={42} />
      <Skeleton variant="text" width="82%" />
      <Box sx={{ display: "flex", gap: 1, my: 2 }}>
        <Skeleton variant="rounded" width={86} height={32} />
        <Skeleton variant="rounded" width={112} height={32} />
      </Box>
      <Skeleton variant="rounded" height={92} sx={{ mb: 3 }} />
      <Box sx={{ display: "grid", gridTemplateColumns: { xs: "1fr", md: "1fr 1fr" }, gap: 3 }}>
        <Box>
          <Skeleton variant="text" width="42%" />
          {[0, 1, 2, 3].map((i) => (
            <Skeleton key={i} variant="text" width={`${86 - i * 8}%`} />
          ))}
        </Box>
        <Box>
          <Skeleton variant="text" width="36%" />
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} variant="text" width={`${88 - i * 10}%`} />
          ))}
        </Box>
      </Box>
    </Box>
  );
}

// Shared recipe card: the click-through detail object for recipe references
// across the app. It intentionally combines the high-level cooking facts,
// honest nutrition coverage, and enough ingredients/steps context to evaluate
// the recipe without entering edit mode.
export default function RecipeCardDialog({
  recipeId,
  onClose,
}: {
  recipeId: number | null;
  onClose: () => void;
}) {
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down("sm"));

  const recipeQuery = useQuery({
    queryKey: ["recipe", recipeId],
    queryFn: () => api.getRecipe(recipeId!),
    enabled: recipeId != null,
  });
  const nutritionQuery = useQuery({
    queryKey: ["recipeNutrition", recipeId],
    queryFn: () => api.getRecipeNutrition(recipeId!),
    enabled: recipeId != null,
  });

  const recipe = recipeQuery.data;
  const nutrition = nutritionQuery.data;
  const calories = nutrition
    ? nutrientNamed(nutrition.entries, ["Calories", "Energy"])
    : undefined;
  const minutes = recipe ? totalTime(recipe) : null;
  const cuisine = recipe ? cuisineCategory(recipe) : undefined;
  const dietary = recipe ? dietaryCategories(recipe) : [];

  const sections = useMemo(() => {
    const items = recipe?.recipeItems ?? [];
    const groups: { key: string; name: string | null; items: RecipeItem[] }[] = [];
    for (const item of items) {
      const name = item.section ?? null;
      const last = groups[groups.length - 1];
      if (last && last.name === name) {
        last.items.push(item);
      } else {
        groups.push({ key: recipeItemKey(item), name, items: [item] });
      }
    }
    return groups;
  }, [recipe]);

  const steps = useMemo(
    () => [...(recipe?.recipeSteps ?? [])].sort((a, b) => a.stepNumber - b.stepNumber),
    [recipe]
  );

  return (
    <Dialog
      open={recipeId != null}
      onClose={onClose}
      fullWidth
      fullScreen={fullScreen}
      maxWidth="md"
      aria-labelledby="recipe-card-title"
      slotProps={{
        paper: {
          sx: {
            borderRadius: fullScreen ? 0 : 3,
            overflow: "hidden",
            bgcolor: "background.paper",
          },
        },
      }}
    >
      {recipeQuery.isLoading ? (
        <RecipeCardSkeleton />
      ) : recipeQuery.error ? (
        <DialogContent>
          <Alert severity="error">{(recipeQuery.error as Error).message}</Alert>
        </DialogContent>
      ) : recipe ? (
        <>
          <Box
            sx={{
              px: 3,
              py: 2.5,
              bgcolor: alpha(theme.palette.primary.main, theme.palette.mode === "dark" ? 0.16 : 0.09),
              borderBottom: "1px solid",
              borderColor: "divider",
            }}
          >
            <Box sx={{ display: "flex", alignItems: "flex-start", gap: 2 }}>
              <Box sx={{ flexGrow: 1, minWidth: 0 }}>
                <Typography id="recipe-card-title" variant="h4" sx={{ fontWeight: 700, textWrap: "balance" }}>
                  {recipe.recipeName}
                </Typography>
                {recipe.description && (
                  <Typography variant="body2" color="text.secondary" sx={{ mt: 0.75, maxWidth: "68ch" }}>
                    {recipe.description}
                  </Typography>
                )}
              </Box>
              <IconButton aria-label="Close recipe card" onClick={onClose} size="small">
                <CloseIcon />
              </IconButton>
            </Box>
            <Box sx={{ display: "flex", flexWrap: "wrap", gap: 1, mt: 1.5 }}>
              {cuisine && (
                <Chip
                  label={cuisine.categoryName}
                  size="small"
                  color="primary"
                  variant="outlined"
                  data-testid="recipe-card-cuisine"
                />
              )}
              {dietary.map((c) => (
                <Chip
                  key={c.categoryID}
                  label={c.categoryName}
                  size="small"
                  color="secondary"
                  variant="outlined"
                  data-testid="recipe-card-dietary"
                />
              ))}
              {!cuisine && dietary.length === 0 && (
                <Typography variant="caption" color="text.secondary">
                  No cuisine or dietary tags yet
                </Typography>
              )}
            </Box>
          </Box>

          <DialogContent sx={{ px: 3, py: 3 }}>
            <Box
              sx={{
                display: "grid",
                gridTemplateColumns: { xs: "1fr", sm: "repeat(3, 1fr)" },
                gap: "1px",
                bgcolor: "divider",
                border: "1px solid",
                borderColor: "divider",
                borderRadius: 2,
                overflow: "hidden",
                mb: 2,
              }}
            >
              <MetaStat
                icon={<AccessTimeIcon fontSize="small" />}
                label="Total time"
                value={minutes == null ? "—" : `${minutes} min`}
                caption={timeCaption(recipe)}
              />
              <MetaStat
                icon={<LocalFireDepartmentIcon fontSize="small" />}
                label="Calories"
                value={
                  nutritionQuery.isLoading ? (
                    <Skeleton width={64} />
                  ) : nutritionQuery.error ? (
                    "Unavailable"
                  ) : calories ? (
                    `${formatAmount(calories.amount)} ${calories.unit}`
                  ) : (
                    "No data"
                  )
                }
                caption="per serving"
              />
              <MetaStat
                icon={<RestaurantIcon fontSize="small" />}
                label="Servings"
                value={recipe.servings ?? "—"}
                caption="per recipe"
              />
            </Box>

            {(recipe.allergyWarnings?.length ?? 0) > 0 && (
              <AllergyWarningsAlert warnings={recipe.allergyWarnings} sx={{ mb: 2 }} />
            )}

            {nutritionQuery.error && (
              <Alert severity="warning" sx={{ mb: 2 }}>
                Nutrition couldn't be loaded. {(nutritionQuery.error as Error).message}
              </Alert>
            )}

            {nutrition && (
              <Box sx={{ mb: 2 }}>
                <NutritionTotalsPanel
                  nutrition={nutrition}
                  heading="Nutrition per serving"
                  hideCaloriesHero
                  testIdPrefix="recipe-card-nutrition"
                />
              </Box>
            )}

            <Box sx={{ mb: 2 }}>
              <Typography variant="subtitle2" gutterBottom>
                Allergen information
              </Typography>
              <AllergenFlagsLine allergens={recipe.allergens} />
            </Box>

            <Divider sx={{ my: 2 }} />

            <Box
              sx={{
                display: "grid",
                gridTemplateColumns: { xs: "1fr", md: "1fr 1fr" },
                gap: 3,
              }}
            >
              <Box>
                <Typography variant="h6" gutterBottom>
                  Ingredients
                </Typography>
                {sections.every((s) => s.items.length === 0) && (
                  <Typography variant="body2" color="text.secondary">
                    No ingredients listed yet
                  </Typography>
                )}
                {sections.map((section, sectionIndex) => (
                  <Box key={section.key}>
                    {section.name && (
                      <Typography
                        variant="subtitle2"
                        color="text.secondary"
                        sx={{ mt: sectionIndex > 0 ? 1.5 : 0 }}
                      >
                        {section.name}
                      </Typography>
                    )}
                    <List dense disablePadding>
                      {section.items.map((item) => (
                        <ListItem key={recipeItemKey(item)} disableGutters>
                          <ListItemText
                            primary={
                              <Typography variant="body2">
                                {recipeLineText(item)}
                                {item.isOptional ? " (optional)" : ""}
                              </Typography>
                            }
                            secondary={item.notes}
                          />
                        </ListItem>
                      ))}
                    </List>
                  </Box>
                ))}
              </Box>
              <Box>
                <Typography variant="h6" gutterBottom>
                  Steps
                </Typography>
                {steps.length === 0 && (
                  <Typography variant="body2" color="text.secondary">
                    No steps written yet
                  </Typography>
                )}
                <List dense disablePadding>
                  {steps.map((step) => (
                    <ListItem key={step.recipeStepID} disableGutters alignItems="flex-start">
                      <ListItemText
                        primary={
                          <Typography variant="body2">
                            {step.stepNumber}. {step.instruction}
                          </Typography>
                        }
                        secondary={
                          step.durationMinutes != null ? `${step.durationMinutes} min` : undefined
                        }
                      />
                    </ListItem>
                  ))}
                </List>
              </Box>
            </Box>
          </DialogContent>
          <DialogActions sx={{ px: 3, py: 2, borderTop: "1px solid", borderColor: "divider" }}>
            <Button component={Link} href={`/member/recipes/${recipe.recipeID}`}>
              Open full recipe
            </Button>
            <Button variant="contained" onClick={onClose}>
              Close
            </Button>
          </DialogActions>
        </>
      ) : (
        <DialogContent>
          <Alert severity="warning">Recipe not found</Alert>
        </DialogContent>
      )}
    </Dialog>
  );
}

// Small text-action wrapper for recipe references inside dense product UI.
// It owns the dialog state so tables, planner cells, and suggestion cards only
// render a familiar recipe-name action.
export function RecipeCardButton({
  recipeId,
  children,
  sx,
}: {
  recipeId: number;
  children: ReactNode;
  sx?: SxProps<Theme>;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button
        type="button"
        variant="text"
        size="small"
        onClick={(event) => {
          event.stopPropagation();
          setOpen(true);
        }}
        sx={[
          {
            p: 0,
            minWidth: 0,
            justifyContent: "flex-start",
            textAlign: "left",
            textTransform: "none",
            font: "inherit",
            lineHeight: "inherit",
            verticalAlign: "baseline",
          },
          ...(Array.isArray(sx) ? sx : sx ? [sx] : []),
        ]}
      >
        {children}
      </Button>
      <RecipeCardDialog recipeId={open ? recipeId : null} onClose={() => setOpen(false)} />
    </>
  );
}
