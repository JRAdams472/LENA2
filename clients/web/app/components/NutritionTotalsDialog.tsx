"use client";

import type { ReactNode } from "react";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import IconButton from "@mui/material/IconButton";
import Skeleton from "@mui/material/Skeleton";
import Typography from "@mui/material/Typography";
import useMediaQuery from "@mui/material/useMediaQuery";
import { alpha, useTheme } from "@mui/material/styles";
import CloseIcon from "@mui/icons-material/Close";
import LocalFireDepartmentIcon from "@mui/icons-material/LocalFireDepartment";
import type { NutritionEntry, NutritionTotals } from "@/lib/types";

export function formatNutrientAmount(amount: number): string {
  const abs = Math.abs(amount);
  return new Intl.NumberFormat(undefined, {
    maximumFractionDigits: abs >= 100 ? 0 : abs >= 10 ? 1 : 2,
  }).format(amount);
}

export function nutrientNamed(
  entries: NutritionEntry[],
  names: string[]
): NutritionEntry | undefined {
  const wanted = new Set(names.map((n) => n.toLowerCase()));
  return entries.find((e) => wanted.has(e.name.toLowerCase()));
}

export function isPartialNutrition(nutrition: NutritionTotals): boolean {
  const c = nutrition.completeness;
  return (
    nutrition.warnings.length > 0 ||
    c.unknownMassLineCount > 0 ||
    (c.totalMassGrams > 0 && c.fraction < 0.999)
  );
}

function coverageText(nutrition: NutritionTotals): string {
  const c = nutrition.completeness;
  const percent = Math.round(c.fraction * 100);
  const unknown = c.unknownMassLineCount;
  const unknownText =
    unknown === 0
      ? null
      : `${unknown} ingredient line${unknown === 1 ? "" : "s"} couldn't be measured`;
  if (c.totalMassGrams <= 0) {
    return unknownText ?? "No measurable ingredient mass yet";
  }
  const measuredText =
    percent >= 100
      ? "the measurable ingredients are fully covered"
      : `${percent}% of measurable ingredient weight is covered`;
  return [unknownText, measuredText].filter(Boolean).join("; ");
}

// Backend conversion warnings carry internal item IDs for diagnostics. The
// panel translates them into the action a cook/admin can actually take.
function nutritionCaveats(warnings: string[]): string[] {
  const caveats = new Set<string>();
  for (const warning of warnings) {
    if (warning.includes("no serving count")) {
      caveats.add("Add a serving count before per-serving nutrition can be counted");
    } else if (warning.includes("no linked item or direct nutrition")) {
      caveats.add("Some ingredients are not linked to nutrition data yet");
    } else if (
      warning.includes("cannot convert") ||
      warning.includes("no net weight") ||
      warning.includes("unit metadata missing")
    ) {
      caveats.add("Some count or volume lines need portion weights before they can be counted");
    } else {
      caveats.add("Some nutrition rows need review before they can be counted");
    }
  }
  return [...caveats];
}

// The backend reports unmeasurable-line reasons as stable category strings;
// the panel translates them into the action that would make the line
// countable.
function unmeasurableReasonText(reason: string): string {
  switch (reason) {
    case "count_unit_without_weight":
      return "counted in units with no weight on record — add a portion weight or net weight";
    case "volume_unit_without_conversion":
      return "measured by volume with no weight conversion — add a portion weight";
    default:
      return "units can't be converted to a weight";
  }
}

const KEY_NUTRIENTS = ["Protein", "Carbohydrates", "Fat", "Fiber", "Sugar", "Sodium"];

function NutrientRow({ entry, strong = false }: { entry: NutritionEntry; strong?: boolean }) {
  return (
    <Box
      sx={{
        display: "flex",
        alignItems: "baseline",
        justifyContent: "space-between",
        gap: 2,
        py: 0.75,
        borderBottom: "1px solid",
        borderColor: "divider",
        "&:last-child": { borderBottom: 0 },
      }}
    >
      <Typography variant="body2" color={strong ? "text.primary" : "text.secondary"}>
        {entry.name}
      </Typography>
      <Typography
        variant="body2"
        sx={{
          fontWeight: strong ? 700 : 500,
          fontVariantNumeric: "tabular-nums",
          whiteSpace: "nowrap",
        }}
      >
        {formatNutrientAmount(entry.amount)} {entry.unit}
      </Typography>
    </Box>
  );
}

function CaloriesHero({
  entry,
  caption,
}: {
  entry: NutritionEntry;
  caption?: string;
}) {
  const theme = useTheme();
  return (
    <Box
      sx={{
        display: "flex",
        alignItems: "center",
        gap: 1.5,
        py: 1.5,
        borderBottom: "2px solid",
        borderColor: "divider",
      }}
    >
      <Box
        sx={{
          width: 40,
          height: 40,
          borderRadius: 2,
          flexShrink: 0,
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          color: "primary.main",
          bgcolor: alpha(theme.palette.primary.main, theme.palette.mode === "dark" ? 0.18 : 0.1),
        }}
      >
        <LocalFireDepartmentIcon />
      </Box>
      <Box sx={{ minWidth: 0 }}>
        <Typography
          component="span"
          sx={{
            fontSize: "1.75rem",
            fontWeight: 700,
            lineHeight: 1.1,
            fontVariantNumeric: "tabular-nums",
            display: "block",
          }}
          data-testid="nutrition-panel-calories"
        >
          {formatNutrientAmount(entry.amount)} {entry.unit}
        </Typography>
        {caption && (
          <Typography variant="caption" color="text.secondary">
            {caption}
          </Typography>
        )}
      </Box>
    </Box>
  );
}

// Shared label-style nutrition rendering: calories foremost, key macros as
// the primary reading rows, extended nutrients secondary, and the honesty
// constraint visible — partial coverage is a designed state, complete
// coverage a quiet caption. Used inside the meal/day nutrition popups and
// the recipe card so every surface reads the same.
export function NutritionTotalsPanel({
  nutrition,
  heading,
  caloriesCaption,
  hideCaloriesHero = false,
  // Aggregation surfaces (recipes, meals, days) report ingredient-mass
  // coverage; direct panels (items) have no such concept, so they pass
  // null to keep aggregation language off the panel.
  coverageCompleteLabel = "Complete ingredient coverage",
  testIdPrefix = "nutrition-panel",
}: {
  nutrition: NutritionTotals;
  heading: ReactNode;
  caloriesCaption?: string;
  hideCaloriesHero?: boolean;
  coverageCompleteLabel?: string | null;
  testIdPrefix?: string;
}) {
  const entries = nutrition.entries ?? [];
  const calories = nutrientNamed(entries, ["Calories", "Energy"]);
  const keyNutrients = KEY_NUTRIENTS.map((name) => nutrientNamed(entries, [name])).filter(
    (e): e is NutritionEntry => e !== undefined
  );
  const keyNames = new Set(
    ["Calories", "Energy", ...KEY_NUTRIENTS].map((n) => n.toLowerCase())
  );
  const extended = entries
    .filter((e) => !keyNames.has(e.name.toLowerCase()))
    .sort((a, b) => a.name.localeCompare(b.name));
  const partial = isPartialNutrition(nutrition);
  const caveats = nutritionCaveats(nutrition.warnings);

  if (entries.length === 0) {
    return (
      <Box
        sx={{
          border: "1px dashed",
          borderColor: "divider",
          borderRadius: 2,
          p: 2,
        }}
        data-testid={`${testIdPrefix}-empty`}
      >
        <Typography variant="subtitle2">No nutrition data yet</Typography>
        <Typography variant="body2" color="text.secondary">
          Nutrient rows need to be linked before calories and macros can be counted.
        </Typography>
        {caveats.map((caveat) => (
          <Typography key={caveat} variant="caption" color="warning.main" sx={{ display: "block", mt: 0.5 }}>
            {caveat}
          </Typography>
        ))}
      </Box>
    );
  }

  return (
    <Box data-testid={testIdPrefix}>
      <Box sx={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 2 }}>
        <Typography variant="h6">{heading}</Typography>
        {!partial && coverageCompleteLabel && (
          <Typography variant="caption" color="text.secondary">
            {coverageCompleteLabel}
          </Typography>
        )}
      </Box>
      {partial && (
        <Alert severity="warning" sx={{ my: 1 }} data-testid={`${testIdPrefix}-partial`}>
          Partial nutrition: {coverageText(nutrition)}.
          {nutrition.completeness.unmeasurableLines.length > 0 && (
            <Box component="ul" sx={{ m: 0, mt: 1, pl: 2.5 }} data-testid={`${testIdPrefix}-unmeasurable`}>
              {nutrition.completeness.unmeasurableLines.map((line, i) => (
                <Typography component="li" variant="body2" key={`${line.name}-${i}`} sx={{ mt: 0.5 }}>
                  <Box component="span" sx={{ fontWeight: 600 }}>
                    {formatNutrientAmount(line.quantity)} {line.unit} — {line.name}
                  </Box>
                  {": "}
                  {unmeasurableReasonText(line.reason)}
                </Typography>
              ))}
            </Box>
          )}
        </Alert>
      )}
      {calories && !hideCaloriesHero && (
        <CaloriesHero entry={calories} caption={caloriesCaption} />
      )}
      {keyNutrients.length > 0 && (
        <Box>
          {keyNutrients.map((entry) => (
            <NutrientRow key={entry.name} entry={entry} strong={entry.name === "Protein"} />
          ))}
        </Box>
      )}
      {extended.length > 0 && (
        <Box sx={{ mt: 2 }}>
          <Typography variant="caption" color="text.secondary" sx={{ display: "block", mb: 0.5 }}>
            More nutrients
          </Typography>
          <Box
            sx={{
              display: "grid",
              gridTemplateColumns: { xs: "1fr", sm: "1fr 1fr" },
              columnGap: 3,
            }}
          >
            {extended.map((entry) => (
              <Box
                key={entry.name}
                sx={{
                  display: "flex",
                  alignItems: "baseline",
                  justifyContent: "space-between",
                  gap: 1.5,
                  py: 0.25,
                }}
              >
                <Typography variant="caption" color="text.secondary">
                  {entry.name}
                </Typography>
                <Typography
                  variant="caption"
                  color="text.secondary"
                  sx={{ fontVariantNumeric: "tabular-nums", whiteSpace: "nowrap" }}
                >
                  {formatNutrientAmount(entry.amount)} {entry.unit}
                </Typography>
              </Box>
            ))}
          </Box>
        </Box>
      )}
      {caveats.length > 0 && (
        <Box sx={{ mt: 1 }}>
          {caveats.map((caveat) => (
            <Typography key={caveat} variant="caption" color="warning.main" sx={{ display: "block" }}>
              {caveat}
            </Typography>
          ))}
        </Box>
      )}
    </Box>
  );
}

function NutritionDialogSkeleton() {
  return (
    <Box>
      <Skeleton variant="text" width="45%" height={32} />
      <Box sx={{ display: "flex", alignItems: "center", gap: 1.5, py: 1.5 }}>
        <Skeleton variant="rounded" width={40} height={40} />
        <Box sx={{ flexGrow: 1 }}>
          <Skeleton variant="text" width="38%" height={36} />
          <Skeleton variant="text" width="26%" />
        </Box>
      </Box>
      {[0, 1, 2, 3, 4, 5].map((i) => (
        <Box key={i} sx={{ display: "flex", justifyContent: "space-between", py: 0.75 }}>
          <Skeleton variant="text" width={`${34 + (i % 3) * 9}%`} />
          <Skeleton variant="text" width="18%" />
        </Box>
      ))}
    </Box>
  );
}

// The per-meal / per-day nutrition popup: a quiet dialog whose whole job is
// the nutrition label. Loading mirrors the final layout so the popup never
// jumps; errors are explicit rather than empty numbers.
export default function NutritionTotalsDialog({
  open,
  onClose,
  title,
  subtitle,
  heading,
  caloriesCaption,
  coverageCompleteLabel,
  nutrition,
  isLoading,
  error,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  subtitle?: string;
  heading: ReactNode;
  caloriesCaption?: string;
  coverageCompleteLabel?: string | null;
  nutrition: NutritionTotals | undefined;
  isLoading: boolean;
  error: Error | null;
}) {
  const theme = useTheme();
  const fullScreen = useMediaQuery(theme.breakpoints.down("sm"));

  return (
    <Dialog
      open={open}
      onClose={onClose}
      fullWidth
      fullScreen={fullScreen}
      maxWidth="sm"
      aria-labelledby="nutrition-totals-title"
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
            <Typography id="nutrition-totals-title" variant="h5" sx={{ fontWeight: 700 }}>
              {title}
            </Typography>
            {subtitle && (
              <Typography variant="body2" color="text.secondary" sx={{ mt: 0.5 }}>
                {subtitle}
              </Typography>
            )}
          </Box>
          <IconButton aria-label="Close nutrition card" onClick={onClose} size="small">
            <CloseIcon />
          </IconButton>
        </Box>
      </Box>
      <DialogContent sx={{ px: 3, py: 3 }}>
        {isLoading ? (
          <NutritionDialogSkeleton />
        ) : error ? (
          <Alert severity="error">{error.message}</Alert>
        ) : nutrition ? (
          <NutritionTotalsPanel
            nutrition={nutrition}
            heading={heading}
            caloriesCaption={caloriesCaption}
            coverageCompleteLabel={coverageCompleteLabel}
          />
        ) : null}
      </DialogContent>
      <DialogActions sx={{ px: 3, py: 2, borderTop: "1px solid", borderColor: "divider" }}>
        <Button variant="contained" onClick={onClose}>
          Close
        </Button>
      </DialogActions>
    </Dialog>
  );
}
