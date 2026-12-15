"use client";

import { createElement, useMemo, useState } from "react";
import Link from "next/link";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { useMe } from "@/app/auth/useMe";
import Typography from "@mui/material/Typography";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Chip from "@mui/material/Chip";
import CircularProgress from "@mui/material/CircularProgress";
import Alert from "@mui/material/Alert";
import Paper from "@mui/material/Paper";
import Skeleton from "@mui/material/Skeleton";
import FreeBreakfastIcon from "@mui/icons-material/FreeBreakfast";
import LunchDiningIcon from "@mui/icons-material/LunchDining";
import DinnerDiningIcon from "@mui/icons-material/DinnerDining";
import LocalCafeIcon from "@mui/icons-material/LocalCafe";
import CakeIcon from "@mui/icons-material/Cake";
import SetMealIcon from "@mui/icons-material/SetMeal";
import RestaurantIcon from "@mui/icons-material/Restaurant";
import {
  styled,
  useColorScheme,
  useTheme,
  Theme,
} from "@mui/material/styles";
import { Recipe } from "@/lib/types";
import { lineClamp, paletteFor } from "@/lib/themeVars";
import Fade from "@mui/material/Fade";
import SectionHeader from "@/app/components/SectionHeader";
import StatusChip from "@/app/components/StatusChip";
import EmptyState from "@/app/components/EmptyState";
import { RecipeCardButton } from "@/app/components/RecipeCardDialog";
import LightbulbOutlinedIcon from "@mui/icons-material/LightbulbOutlined";
import { sizeBadge, stripSize } from "@/lib/format";

const MEAL_TYPES = ["Breakfast", "Lunch", "Dinner"];

const MEAL_ICONS = [FreeBreakfastIcon, LunchDiningIcon, DinnerDiningIcon];

const REASON_LABELS: Record<string, string> = {
  ingredient_overlap: "Similar to your menu",
  rating_recency: "Due for a revisit",
  collaborative_filtering: "Recommended for you",
  category_affinity: "Matches your household's tastes",
  household_trending: "Trending in your household",
};

function reasonLabel(reason: string) {
  return REASON_LABELS[reason] ?? "Recommended for you";
}

// design.md --accent-terracotta / --accent-wheat: the two warm accents that
// don't have a MUI palette slot. Sage/olive come from theme tokens; the
// dark values lift for contrast on the charcoal canvas.
const TERRACOTTA = { light: "#C0876B", dark: "#D09B7F" };
const WHEAT = { light: "#D9B26A", dark: "#E3C584" };

// Deterministic accent per recipe so suggestion tiles differentiate
// without real photos: sage, olive, terracotta, wheat. Palette tokens go
// through theme.vars so they resolve per color scheme; the warm accents
// have no palette slot and pick a concrete value from `dark`.
function accentFor(theme: Theme, dark: boolean, recipeID: number) {
  const accents = [
    paletteFor(theme).primary.main,
    paletteFor(theme).success.main,
    dark ? TERRACOTTA.dark : TERRACOTTA.light,
    dark ? WHEAT.dark : WHEAT.light,
  ];
  return accents[Math.abs(recipeID) % accents.length];
}

// Category/dish-type keywords drive the suggestion tile icon.
function suggestionIcon(recipe: Recipe) {
  const text = (recipe.categories ?? [])
    .map((c) => `${c.group?.groupName ?? ""} ${c.categoryName}`)
    .join(" ")
    .toLowerCase();
  if (/breakfast|brunch/.test(text)) return FreeBreakfastIcon;
  if (/café|cafe|coffee|beverage|drink/.test(text)) return LocalCafeIcon;
  if (/dessert|cake|sweet|baking|pastry|cookie/.test(text)) return CakeIcon;
  if (/seafood|fish/.test(text)) return SetMealIcon;
  if (/dinner|supper|main course/.test(text)) return DinnerDiningIcon;
  if (/lunch|salad|sandwich/.test(text)) return LunchDiningIcon;
  return RestaurantIcon;
}

function suggestionMeta(recipe: Recipe): string {
  const parts: string[] = [];
  const mins = (recipe.prepTimeMinutes ?? 0) + (recipe.cookTimeMinutes ?? 0);
  if (mins > 0) parts.push(`${mins} min`);
  if (recipe.averageRating != null)
    parts.push(`★ ${recipe.averageRating.toFixed(1)}`);
  return parts.join(" · ");
}

const PlanMealLink = styled(Link)(({ theme }) => ({
  display: "inline-flex",
  alignItems: "center",
  fontSize: "0.75rem",
  fontWeight: 500,
  fontStyle: "normal",
  color: paletteFor(theme).text.secondary,
  backgroundColor: paletteFor(theme).background.paper,
  border: `1px dashed ${paletteFor(theme).divider}`,
  borderRadius: 999,
  padding: "5px 12px",
  textDecoration: "none",
  "&:hover": {
    backgroundColor: `color-mix(in srgb, ${paletteFor(theme).primary.main} 8%, transparent)`,
  },
}));

function DashboardSkeleton() {
  return (
    <Box>
      <Skeleton variant="text" width={220} height={40} />
      <Skeleton variant="text" width={320} height={28} sx={{ mb: 2 }} />
      <Paper sx={{ p: 2 }}>
        <Skeleton variant="text" width={140} height={28} />
        <Box
          sx={{
            display: "grid",
            gridTemplateColumns: { xs: "1fr", sm: "repeat(3, 1fr)" },
            gap: 2,
            mt: 1,
          }}
        >
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} variant="rounded" height={80} />
          ))}
        </Box>
      </Paper>
      <Box
        sx={{
          display: "grid",
          gridTemplateColumns: { xs: "1fr", md: "1fr 1fr" },
          gap: 3,
          mt: 3,
        }}
      >
        <Skeleton variant="rounded" height={220} />
        <Skeleton variant="rounded" height={160} />
      </Box>
    </Box>
  );
}



export default function Dashboard() {
  const theme = useTheme();
  // Resolved scheme for JS-side color picks — theme.palette.mode is static
  // under colorSchemeSelector:"class".
  const { mode, systemMode } = useColorScheme();
  const isDark = (mode === "system" ? systemMode : mode) === "dark";
  const today = useMemo(() => {
    const d = new Date();
    d.setHours(0, 0, 0, 0);
    return d;
  }, []);
  const todayDay = today.getDay();

  const plansQuery = useQuery({
    queryKey: ["currentMealPlan", "dashboard"],
    queryFn: () => api.getCurrentMealPlan(),
  });

  const activePlanId = plansQuery.data?.mealPlanID ?? null;

  const planQuery = useQuery({
    queryKey: ["mealPlan", activePlanId],
    queryFn: () => api.getMealPlan(activePlanId!),
    enabled: !!activePlanId,
  });

  const suggestionsQuery = useQuery({
    queryKey: ["recommendedRecipes"],
    queryFn: () => api.getRecommendedRecipes(10),
  });

  const restockQuery = useQuery({
    queryKey: ["suggestedRestock"],
    queryFn: () => api.getSuggestedRestockItems(5),
  });

  // Restock rows can add straight into the most recent grocery list —
  // one active shopping list at a time is the household norm, so the
  // newest list is the right destination. No list yet means no affordance
  // (the section already links to the lists page).
  const latestListQuery = useQuery({
    queryKey: ["groceryLists"],
    queryFn: () => api.getGroceryLists(),
  });
  const latestList = latestListQuery.data?.[0];
  const addRestockMutation = useMutation({
    mutationFn: (it: { itemID: number }) =>
      api.addGroceryListItem(latestList!.groceryListID, {
        itemID: it.itemID,
        ingredientID: null,
        manualItemName: null,
        quantityNeeded: 1,
        unitOfMeasure: null,
        source: "Restock",
        isChecked: false,
      } as Parameters<typeof api.addGroceryListItem>[1]),
    onSuccess: (_, it) => {
      setAddedRestock((prev) => new Set(prev).add(it.itemID));
      queryClient.invalidateQueries({ queryKey: ["groceryLists"] });
    },
  });

  const queryClient = useQueryClient();
  const { me } = useMe();
  // A household I solely own is merge-eligible on invite accept — the
  // household page carries the merge dialog, so dashboard Accept routes
  // there instead of silently forfeiting the merge.
  const householdsQuery = useQuery({
    queryKey: ["myHouseholds"],
    queryFn: () => api.getMyHouseholds(),
  });
  const mergeSource = (householdsQuery.data ?? []).find(
    (h) => h.members.length === 1 && h.myRole === "OWNER"
  );

  const invitesQuery = useQuery({
    queryKey: ["householdInvites"],
    queryFn: () => api.getHouseholdInvites(),
  });
  const pendingIncoming = useMemo(
    () =>
      (invitesQuery.data ?? []).filter(
        (i) => i.status === "PENDING" && i.toUser.userID === me?.userID
      ),
    [invitesQuery.data, me?.userID]
  );
  const inviteAction = useMutation({
    mutationFn: async ({ id, accept }: { id: number; accept: boolean }): Promise<unknown> =>
      accept ? api.acceptHouseholdInvite(id) : api.declineHouseholdInvite(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["householdInvites"] });
      queryClient.invalidateQueries({ queryKey: ["myHousehold"] });
    },
  });

  const [addedRestock, setAddedRestock] = useState<Set<number>>(new Set());

  const todaySlots = useMemo(() => {
    if (!planQuery.data?.mealSlots) return [];
    return planQuery.data.mealSlots.filter((s) => s.dayOfWeek === todayDay);
  }, [planQuery.data, todayDay]);

  if (plansQuery.isLoading) return <DashboardSkeleton />;
  if (plansQuery.error)
    return <Alert severity="error">{(plansQuery.error as Error).message}</Alert>;
  if (planQuery.isLoading) return <DashboardSkeleton />;
  if (planQuery.error)
    return <Alert severity="error">{(planQuery.error as Error).message}</Alert>;

  return (
    // Skeleton unmounts first; content fades in — the spec'd crossfade.
    <Fade in timeout={theme.transitions.duration.complex}>
    <Box>
      <Typography variant="h4" gutterBottom>
        Dashboard
      </Typography>
      <Typography variant="h6" color="text.secondary" gutterBottom>
        {today.toLocaleDateString(undefined, {
          weekday: "long",
          month: "long",
          day: "numeric",
        })}{" "}
        — here's what's cooking
      </Typography>
      {pendingIncoming.length > 0 && (
        <Paper sx={{ p: 2, mb: 2 }}>
          <Typography variant="h6" gutterBottom>
            Household invitations
          </Typography>
          {pendingIncoming.map((inv) => (
            <Box
              key={inv.inviteID}
              sx={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                gap: 2,
              }}
            >
              <Typography>
                {inv.fromUser.displayName ??
                  [inv.fromUser.firstName, inv.fromUser.lastName]
                    .filter(Boolean)
                    .join(" ") ??
                  `User ${inv.fromUser.userID}`}{" "}
                invited you to their household
              </Typography>
              <Box sx={{ display: "flex", gap: 1 }}>
                {mergeSource ? (
                  <Button
                    size="small"
                    variant="contained"
                    component={Link}
                    href="/member/household"
                  >
                    Accept
                  </Button>
                ) : (
                  <Button
                    size="small"
                    variant="contained"
                    onClick={() =>
                      inviteAction.mutate({ id: inv.inviteID, accept: true })
                    }
                    disabled={inviteAction.isPending}
                  >
                    Accept
                  </Button>
                )}
                <Button
                  size="small"
                  onClick={() =>
                    inviteAction.mutate({ id: inv.inviteID, accept: false })
                  }
                  disabled={inviteAction.isPending}
                >
                  Decline
                </Button>
              </Box>
            </Box>
          ))}
        </Paper>
      )}
      <Paper sx={{ p: 2 }}>
        <SectionHeader
          title="Today's meals"
          action={
            activePlanId !== null && (
              <Typography variant="body2">
                <Link href={`/member/meal-plans/${activePlanId}`}>Open plan →</Link>
              </Typography>
            )
          }
        />
        {activePlanId === null ? (
          <Typography color="text.secondary">
            No meal plan for this week yet.{" "}
            <PlanMealLink href="/member/meal-plans">Plan one →</PlanMealLink>
          </Typography>
        ) : (
          <Box
            sx={{
              display: "grid",
              gridTemplateColumns: { xs: "1fr", sm: "repeat(3, 1fr)" },
              gap: 2,
            }}
          >
            {MEAL_TYPES.map((meal, mt) => {
              const slot = todaySlots.find((s) => s.mealType === mt);
              return (
                <Box
                  key={meal}
                  sx={{
                    bgcolor: `color-mix(in srgb, ${paletteFor(theme).primary.main} 6%, transparent)`,
                    borderRadius: 2,
                    p: 2,
                  }}
                >
                  <Box
                    sx={{
                      display: "flex",
                      alignItems: "center",
                      gap: 0.75,
                      color: "text.secondary",
                      mb: 0.5,
                    }}
                  >
                    {createElement(MEAL_ICONS[mt], { fontSize: "small" })}
                    <Typography variant="subtitle2">{meal}</Typography>
                  </Box>
                  {slot ? (
                    <Typography variant="body2">
                      {slot.recipeID ? (
                        <RecipeCardButton recipeId={slot.recipeID}>
                          {slot.recipe?.recipeName ?? `Recipe ${slot.recipeID}`}
                        </RecipeCardButton>
                      ) : (
                        "Nothing planned"
                      )}
                    </Typography>
                  ) : (
                    <Box
                      sx={{
                        display: "flex",
                        flexDirection: "column",
                        alignItems: "flex-start",
                        gap: 0.5,
                        py: 0.5,
                      }}
                    >
                      {createElement(MEAL_ICONS[mt], {
                        sx: {
                          fontSize: 40,
                          color: `color-mix(in srgb, ${paletteFor(theme).primary.main} 35%, transparent)`,
                        },
                      })}
                      <Typography variant="body2" color="text.secondary">
                        Nothing planned for {meal.toLowerCase()} yet
                      </Typography>
                      <PlanMealLink href="/member/meal-plans">Plan it →</PlanMealLink>
                    </Box>
                  )}
                </Box>
              );
            })}
          </Box>
        )}
      </Paper>

      <Box
        sx={{
          display: "grid",
          gridTemplateColumns: { xs: "1fr", md: "1fr 1fr" },
          gap: 3,
          mt: 3,
          alignItems: "start",
        }}
      >
        <Paper
          sx={{
            p: 2,
            // Grid children default to min-width:auto — a wide row would
            // otherwise push this card past the phone viewport.
            minWidth: 0,
            gridColumn: {
              md:
                (restockQuery.data ?? []).length === 0 ? "1 / -1" : "auto",
            },
          }}
        >
          <SectionHeader
            title="Delicious ideas for tonight"
            action={
              <Typography variant="body2">
                <Link href="/member/recipes">Browse recipes →</Link>
              </Typography>
            }
          />
        {suggestionsQuery.isLoading && <CircularProgress />}
        {suggestionsQuery.error && (
          <Alert severity="error">
            {(suggestionsQuery.error as Error).message}
          </Alert>
        )}
        {!suggestionsQuery.isLoading &&
          !suggestionsQuery.error &&
          (suggestionsQuery.data ?? []).length === 0 && (
            <EmptyState
              compact
              icon={LightbulbOutlinedIcon}
              title="Nothing to suggest yet"
              description="Rate a few recipes and we'll get ideas flowing."
            />
          )}
          {(suggestionsQuery.data ?? []).length > 0 && (
            <Box sx={{ display: "flex", flexDirection: "column", gap: 1 }}>
              {(suggestionsQuery.data ?? []).slice(0, 5).map((s) => {
                const meta = suggestionMeta(s.recipe);
                return (
                  <Paper
                    key={`${s.recipe.recipeID}-${s.reason}`}
                    variant="outlined"
                    sx={{
                      p: 1.5,
                      display: "flex",
                      alignItems: "center",
                      flexWrap: "wrap",
                      gap: 1.5,
                      transition: theme.transitions.create(
                        ["transform", "border-color"],
                        { duration: theme.transitions.duration.shortest }
                      ),
                      "&:hover": {
                        transform: "translateY(-1px)",
                        borderColor: paletteFor(theme).primary.main,
                      },
                    }}
                  >
                    <Box
                      sx={{
                        width: 48,
                        height: 48,
                        borderRadius: 2,
                        bgcolor: accentFor(theme, isDark, s.recipe.recipeID),
                        color: paletteFor(theme).primary.contrastText,
                        display: "flex",
                        alignItems: "center",
                        justifyContent: "center",
                        flexShrink: 0,
                      }}
                    >
                      {createElement(suggestionIcon(s.recipe))}
                    </Box>
                    <Box sx={{ flexGrow: 1, minWidth: 0 }}>
                      <Typography
                        variant="subtitle2"
                        component="div"
                        sx={lineClamp(2)}
                      >
                        <RecipeCardButton recipeId={s.recipe.recipeID}>
                          {s.recipe.recipeName}
                        </RecipeCardButton>
                      </Typography>
                      {meta && (
                        <Typography
                          variant="caption"
                          color="text.secondary"
                          sx={{ display: "block" }}
                        >
                          {meta}
                        </Typography>
                      )}
                    </Box>
                    <StatusChip tone="success" label={reasonLabel(s.reason)} />
                  </Paper>
                );
              })}
              {(suggestionsQuery.data ?? []).length > 5 && (
                <Typography variant="body2">
                  <Link href="/member/recipes">
                    and {(suggestionsQuery.data ?? []).length - 5} more…
                  </Link>
                </Typography>
              )}
            </Box>
          )}
        </Paper>

        {(restockQuery.data ?? []).length > 0 && (
          <Paper sx={{ p: 2, minWidth: 0 }}>
            <SectionHeader
              title="Time to restock"
              action={
                <Typography variant="body2">
                  <Link href="/member/grocery-lists">Open grocery lists →</Link>
                </Typography>
              }
            />
            <Box sx={{ display: "flex", flexDirection: "column", gap: 1 }}>
              {(restockQuery.data ?? []).map((it) => {
                const size = sizeBadge(it.name, it.unit);
                return (
                  <Box
                    key={it.itemID}
                    sx={{
                      display: "flex",
                      alignItems: "center",
                      flexWrap: "wrap",
                      gap: 1.25,
                    }}
                  >
                    <Box
                      sx={{
                        width: 8,
                        height: 8,
                        borderRadius: "50%",
                        bgcolor: "warning.main",
                        flexShrink: 0,
                      }}
                    />
                    <Typography
                      variant="body2"
                      sx={{ minWidth: 0, ...lineClamp(2) }}
                    >
                      {stripSize(it.name, size, it.brand)}
                      {it.brand && (
                        <Typography
                          component="span"
                          variant="body2"
                          color="text.secondary"
                        >
                          {" "}
                          — {it.brand}
                        </Typography>
                      )}
                    </Typography>
                    {size && (
                      <Chip
                        size="small"
                        variant="outlined"
                        label={size}
                        sx={{
                          color: "text.secondary",
                          borderColor: "divider",
                          "& .MuiChip-label": { px: 1.25 },
                        }}
                      />
                    )}
                    {latestList &&
                      (addedRestock.has(it.itemID) ? (
                        <Chip
                          size="small"
                          color="success"
                          label={`Added to ${latestList.mealPlanName ?? "list"}`}
                          sx={{ ml: "auto" }}
                        />
                      ) : (
                        <Button
                          size="small"
                          variant="outlined"
                          sx={{ ml: "auto" }}
                          disabled={addRestockMutation.isPending}
                          onClick={() => addRestockMutation.mutate(it)}
                        >
                          Add to list
                        </Button>
                      ))}
                  </Box>
                );
              })}
              {addRestockMutation.error && (
                <Alert severity="error">
                  {(addRestockMutation.error as Error).message}
                </Alert>
              )}
            </Box>
          </Paper>
        )}
      </Box>
    </Box>
    </Fade>
  );
}
