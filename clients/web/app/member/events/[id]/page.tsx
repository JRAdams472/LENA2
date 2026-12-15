"use client";

import { Fragment, use, useEffect, useMemo, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { useRouter } from "next/navigation";
import Alert from "@mui/material/Alert";
import Autocomplete from "@mui/material/Autocomplete";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Checkbox from "@mui/material/Checkbox";
import CircularProgress from "@mui/material/CircularProgress";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import DialogTitle from "@mui/material/DialogTitle";
import Divider from "@mui/material/Divider";
import FormControl from "@mui/material/FormControl";
import FormControlLabel from "@mui/material/FormControlLabel";
import IconButton from "@mui/material/IconButton";
import InputLabel from "@mui/material/InputLabel";
import MenuItem from "@mui/material/MenuItem";
import Paper from "@mui/material/Paper";
import Select from "@mui/material/Select";
import Table from "@mui/material/Table";
import TableBody from "@mui/material/TableBody";
import TableCell from "@mui/material/TableCell";
import TableContainer from "@mui/material/TableContainer";
import TableHead from "@mui/material/TableHead";
import TableRow from "@mui/material/TableRow";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import DeleteIcon from "@mui/icons-material/Delete";
import EditIcon from "@mui/icons-material/Edit";
import * as aiSuggest from "@/lib/ai/suggest";
import { useLocalEngineReady } from "@/lib/ai/engineStore";
import { api, EventRecipeStepInput, EventRecipeItemInput } from "@/lib/api";
import { AllergyWarningChip } from "@/app/components/AllergyWarning";
import ConfirmDialog from "@/app/components/ConfirmDialog";
import { fmtDate, fmtQty } from "@/lib/format";
import { EventFixSuggestion, EventRecipe, EventRecipeItem, EventRecipeStep, EventTimelineRecipe, Item, Recipe } from "@/lib/types";
import RecipeAutocomplete from "@/app/components/RecipeAutocomplete";
import { RecipeCardButton } from "@/app/components/RecipeCardDialog";

const MEAL_TYPES = ["breakfast", "lunch", "dinner", "snack", "other"];
const STEP_TYPES = ["prep", "cook", "rest", "wait", "serve", "other"];

// Generate "HH:mm" options at the event's slot granularity.
function timeOptions(granularity: number): string[] {
  const out: string[] = [];
  for (let mins = 0; mins < 24 * 60; mins += granularity) {
    const h = String(Math.floor(mins / 60)).padStart(2, "0");
    const m = String(mins % 60).padStart(2, "0");
    out.push(`${h}:${m}`);
  }
  return out;
}

// Snap a typed "HH:mm" to the nearest slot at the event granularity —
// the slot grid is the event's structure, but typing beats scrolling
// through 96 options to find 18:00.
function snapToSlot(time: string, slots: string[]): string {
  const [h, m] = time.split(":").map(Number);
  if (Number.isNaN(h) || Number.isNaN(m)) return time;
  const minutes = h * 60 + m;
  let best = slots[0];
  let bestDist = Number.POSITIVE_INFINITY;
  for (const t of slots) {
    const [sh, sm] = t.split(":").map(Number);
    const dist = Math.abs(sh * 60 + sm - minutes);
    if (dist < bestDist) {
      bestDist = dist;
      best = t;
    }
  }
  return best ?? time;
}

// Default serve time for a new dish: the slot nearest 18:00 (dinner).
// slots[0] is always 00:00 — a meaningless default for a meal event.
function nearestSlot(slots: string[], targetMinutes = 18 * 60): string {
  let best = slots[0];
  let bestDist = Number.POSITIVE_INFINITY;
  for (const t of slots) {
    const [h, m] = t.split(":").map(Number);
    const dist = Math.abs(h * 60 + m - targetMinutes);
    if (dist < bestDist) {
      bestDist = dist;
      best = t;
    }
  }
  return best ?? "18:00";
}

// The resolver compares targetTime's date to the event date using the
// timestamp's own offset, so emit UTC to keep the two aligned.
function toTargetTime(eventDate: string, hhmm: string): string {
  return `${eventDate}T${hhmm}:00Z`;
}

function hhmmOf(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`;
}

// One-line description of what an EventFixSuggestion will change.
function fixLabel(f: EventFixSuggestion): string {
  const where = f.stepNumber != null ? `, step ${f.stepNumber}` : "";
  switch (f.action) {
    case "shift_serve":
      return `${f.recipeName}: serve ${f.minutes != null && f.minutes > 0 ? "+" : ""}${f.minutes}m`;
    case "set_appliance":
      return `${f.recipeName}${where}: use ${f.appliance}`;
    case "set_duration":
      return `${f.recipeName}${where}: ${f.durationMinutes} min`;
    case "set_dependency":
      return `${f.recipeName}${where}: depends on step ${f.dependsOnStepNumber}`;
  }
}

interface SlotForm {
  eventRecipeID: number | null;
  recipeID: number | null;
  // Resolved object for the picker display — null when free-form or when
  // the linked recipe no longer exists.
  recipe: Recipe | null;
  mealType: string;
  time: string;
  servings: string;
  notes: string;
}

interface StepForm {
  eventRecipeStepID: number | null;
  eventRecipeID: number;
  instruction: string;
  durationMinutes: string;
  stepType: string;
  isPassive: boolean;
  // "" = no dependency; otherwise the earlier step's stepNumber as a string
  // (Select values are strings).
  dependsOnStepNumber: string;
  appliance: string;
}

interface ItemForm {
  eventRecipeItemID: number | null;
  eventRecipeID: number;
  // itemID is preserved from the row being edited (null on
  // ingredient-only rows); item is set when the user picks a different
  // one in the autocomplete.
  itemID: number | null;
  item: Item | null;
  quantity: string;
  unit: string;
  isOptional: boolean;
  notes: string;
}

export default function EventDetailPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  const eventId = Number(id);
  const router = useRouter();
  const queryClient = useQueryClient();
  const [dialogOpen, setDialogOpen] = useState(false);
  const [form, setForm] = useState<SlotForm | null>(null);
  const [stepDialogOpen, setStepDialogOpen] = useState(false);
  const [stepForm, setStepForm] = useState<StepForm | null>(null);
  const [itemDialogOpen, setItemDialogOpen] = useState(false);
  const [itemForm, setItemForm] = useState<ItemForm | null>(null);
  const [itemSearch, setItemSearch] = useState("");
  const [debouncedItemSearch, setDebouncedItemSearch] = useState("");
  const [expandedSlot, setExpandedSlot] = useState<number | null>(null);
  const [showTimeline, setShowTimeline] = useState(false);
  const [fixes, setFixes] = useState<EventFixSuggestion[] | null>(null);
  // Step numbers available as "After step" choices in the step dialog —
  // captured from the slot when the dialog opens.
  const [stepDialogDeps, setStepDialogDeps] = useState<number[]>([]);
  // Shared destructive-action confirmation (dish/step/ingredient/event
  // deletes and the destructive recipe sync all route through it).
  const [confirm, setConfirm] = useState<{
    title: string;
    message: string;
    confirmLabel?: string;
    destructive?: boolean;
    action: () => void;
  } | null>(null);

  const eventQuery = useQuery({
    queryKey: ["foodEvent", eventId],
    queryFn: () => api.getFoodEvent(eventId),
    enabled: !Number.isNaN(eventId),
  });

  const timelineQuery = useQuery({
    queryKey: ["eventTimeline", eventId],
    queryFn: () => api.getEventTimeline(eventId),
    enabled: !Number.isNaN(eventId) && showTimeline,
  });

  const localAIReady = useLocalEngineReady();
  const aiQuery = useQuery({
    queryKey: ["aiAvailable"],
    queryFn: () => api.getAIAvailable(),
    staleTime: 5 * 60 * 1000,
  });
  const aiAvailable = aiQuery.data === true || localAIReady;

  useEffect(() => {
    const t = setTimeout(() => setDebouncedItemSearch(itemSearch), 300);
    return () => clearTimeout(t);
  }, [itemSearch]);

  useEffect(() => {
    if (debouncedItemSearch.trim()) {
      void api.recordSearch("item", debouncedItemSearch);
    }
  }, [debouncedItemSearch]);

  const itemSearchQuery = useQuery({
    queryKey: ["items-search", debouncedItemSearch],
    queryFn: () => api.searchItems(debouncedItemSearch),
    enabled: debouncedItemSearch.length >= 2,
  });

  const event = eventQuery.data;
  const granularity = event?.slotGranularityMinutes ?? 15;
  const slots = useMemo(() => timeOptions(granularity), [granularity]);

  const invalidate = () => {
    queryClient.invalidateQueries({ queryKey: ["foodEvent", eventId] });
    queryClient.invalidateQueries({ queryKey: ["eventTimeline", eventId] });
  };

  const saveSlotMutation = useMutation({
    mutationFn: (f: SlotForm) => {
      const payload = {
        recipeID: f.recipeID,
        mealType: f.mealType,
        targetTime: toTargetTime(event?.eventDate ?? "", f.time),
        servings: f.servings === "" ? null : Number(f.servings),
        notes: f.notes === "" ? null : f.notes,
      };
      return f.eventRecipeID === null
        ? api.addEventRecipe(eventId, payload)
        : api.updateEventRecipe(f.eventRecipeID, payload);
    },
    onSuccess: () => {
      invalidate();
      setDialogOpen(false);
    },
  });

  const removeSlotMutation = useMutation({
    mutationFn: (slotId: number) => api.removeEventRecipe(slotId),
    onSuccess: invalidate,
  });

  const deleteEventMutation = useMutation({
    mutationFn: () => api.deleteFoodEvent(eventId),
    onSuccess: () => router.push("/member/events"),
  });

  const saveStepMutation = useMutation({
    mutationFn: (f: StepForm) => {
      const payload: EventRecipeStepInput = {
        instruction: f.instruction,
        durationMinutes: f.durationMinutes === "" ? null : Number(f.durationMinutes),
        stepType: f.stepType === "" ? null : f.stepType,
        isPassive: f.isPassive,
        dependsOnStepNumber:
          f.dependsOnStepNumber === "" ? null : Number(f.dependsOnStepNumber),
        appliance: f.appliance === "" ? null : f.appliance,
      };
      return f.eventRecipeStepID === null
        ? api.addEventRecipeStep(f.eventRecipeID, payload)
        : api.updateEventRecipeStep(f.eventRecipeStepID, payload);
    },
    onSuccess: () => {
      invalidate();
      setStepDialogOpen(false);
    },
  });

  const removeStepMutation = useMutation({
    mutationFn: (stepId: number) => api.removeEventRecipeStep(stepId),
    onSuccess: invalidate,
  });

  const saveItemMutation = useMutation({
    mutationFn: (f: ItemForm) => {
      const payload: EventRecipeItemInput = {
        itemID: f.item?.itemID ?? f.itemID,
        quantity: Number(f.quantity),
        unit: f.unit,
        isOptional: f.isOptional,
        notes: f.notes === "" ? null : f.notes,
      };
      return f.eventRecipeItemID === null
        ? api.addEventRecipeItem(f.eventRecipeID, payload)
        : api.updateEventRecipeItem(f.eventRecipeItemID, payload);
    },
    onSuccess: () => {
      invalidate();
      setItemDialogOpen(false);
    },
  });

  const removeItemMutation = useMutation({
    mutationFn: (itemId: number) => api.removeEventRecipeItem(itemId),
    onSuccess: invalidate,
  });

  const syncStepsMutation = useMutation({
    mutationFn: (eventRecipeId: number) => api.syncEventRecipe(eventRecipeId),
    onSuccess: invalidate,
  });

  const suggestFixesMutation = useMutation({
    mutationFn: () => aiSuggest.suggestEventFixes(eventId),
    onSuccess: (data) => setFixes(data),
  });

  // Applies one suggestion through the existing mutations — the fix never
  // writes directly; it maps to updateEventRecipe / updateEventRecipeStep.
  const applyFixMutation = useMutation({
    mutationFn: async (f: EventFixSuggestion) => {
      const er = event?.eventRecipes?.find((r) => r.eventRecipeID === f.eventRecipeId);
      if (!er) throw new Error("event recipe not found — refresh the page");
      if (f.action === "shift_serve") {
        if (f.minutes == null) throw new Error("fix is missing minutes");
        const target = new Date(new Date(er.targetTime).getTime() + f.minutes * 60000);
        await api.updateEventRecipe(er.eventRecipeID, { targetTime: target.toISOString() });
        return;
      }
      const step = er.steps?.find((s) => s.stepNumber === f.stepNumber);
      if (!step) throw new Error("step not found — refresh the page");
      const payload: EventRecipeStepInput = {
        instruction: step.instruction,
        durationMinutes: step.durationMinutes,
        stepType: step.stepType,
        isPassive: step.isPassive,
        dependsOnStepNumber: step.dependsOnStepNumber,
        appliance: step.appliance,
      };
      if (f.action === "set_appliance") payload.appliance = f.appliance;
      if (f.action === "set_duration") payload.durationMinutes = f.durationMinutes;
      if (f.action === "set_dependency") payload.dependsOnStepNumber = f.dependsOnStepNumber;
      await api.updateEventRecipeStep(step.eventRecipeStepID, payload);
    },
    onSuccess: (_data, f) => {
      invalidate();
      setFixes((cur) => cur?.filter((x) => x !== f) ?? null);
    },
  });

  const openCreate = () => {
    setForm({
      eventRecipeID: null,
      recipeID: null,
      recipe: null,
      mealType: "dinner",
      time: nearestSlot(slots),
      servings: "",
      notes: "",
    });
    setDialogOpen(true);
  };

  const openEdit = (r: EventRecipe) => {
    setForm({
      eventRecipeID: r.eventRecipeID,
      recipeID: r.recipeID,
      recipe: r.recipe ?? null,
      mealType: r.mealType,
      time: hhmmOf(r.targetTime),
      servings: r.servings != null ? String(r.servings) : "",
      notes: r.notes ?? "",
    });
    setDialogOpen(true);
  };

  const recipeName = (r: EventRecipe) =>
    r.recipe?.recipeName ?? (r.recipeID ? `Recipe ${r.recipeID}` : null);

  const openStepCreate = (r: EventRecipe) => {
    setStepForm({
      eventRecipeStepID: null,
      eventRecipeID: r.eventRecipeID,
      instruction: "",
      durationMinutes: "",
      stepType: "",
      isPassive: false,
      dependsOnStepNumber: "",
      appliance: "",
    });
    setStepDialogDeps((r.steps ?? []).map((s) => s.stepNumber));
    setStepDialogOpen(true);
  };

  const openStepEdit = (r: EventRecipe, s: EventRecipeStep) => {
    setStepForm({
      eventRecipeStepID: s.eventRecipeStepID,
      eventRecipeID: r.eventRecipeID,
      instruction: s.instruction,
      durationMinutes: s.durationMinutes != null ? String(s.durationMinutes) : "",
      stepType: s.stepType ?? "",
      isPassive: s.isPassive,
      dependsOnStepNumber:
        s.dependsOnStepNumber != null ? String(s.dependsOnStepNumber) : "",
      appliance: s.appliance ?? "",
    });
    // A step can't depend on itself — offer only the other steps.
    setStepDialogDeps(
      (r.steps ?? [])
        .map((x) => x.stepNumber)
        .filter((n) => n !== s.stepNumber)
    );
    setStepDialogOpen(true);
  };

  const openItemCreate = (r: EventRecipe) => {
    setItemForm({
      eventRecipeItemID: null,
      eventRecipeID: r.eventRecipeID,
      itemID: 0,
      item: null,
      quantity: "",
      unit: "",
      isOptional: false,
      notes: "",
    });
    setItemSearch("");
    setDebouncedItemSearch("");
    setItemDialogOpen(true);
  };

  const openItemEdit = (r: EventRecipe, i: EventRecipeItem) => {
    setItemForm({
      eventRecipeItemID: i.eventRecipeItemID,
      eventRecipeID: r.eventRecipeID,
      itemID: i.itemID,
      item: null,
      quantity: String(i.baseQuantity),
      unit: i.unit,
      isOptional: i.isOptional,
      notes: i.notes ?? "",
    });
    setItemSearch(i.itemName ?? "");
    setDebouncedItemSearch("");
    setItemDialogOpen(true);
  };

  if (Number.isNaN(eventId)) {
    return <Alert severity="error">Invalid event id</Alert>;
  }
  if (eventQuery.isLoading) return <CircularProgress />;
  if (eventQuery.error) {
    return <Alert severity="error">{(eventQuery.error as Error).message}</Alert>;
  }
  if (!event) return <Alert severity="error">Event not found</Alert>;

  const rows = [...(event.eventRecipes ?? [])].sort((a, b) =>
    a.targetTime.localeCompare(b.targetTime)
  );

  return (
    <Box sx={{ display: "flex", flexDirection: "column", gap: 3 }}>
      <Paper sx={{ p: 3 }}>
        <Box sx={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start" }}>
          <Box>
            <Typography variant="h4" gutterBottom>
              {event.name}
            </Typography>
            <Typography color="text.secondary">
              {fmtDate(event.eventDate)} · {event.slotGranularityMinutes}-minute
              slots
              {!event.isActive && " · inactive"}
            </Typography>
          </Box>
          <Box sx={{ display: "flex", gap: 1 }}>
            <Button variant="contained" onClick={openCreate}>
              Add Dish
            </Button>
            <Button
              variant="outlined"
              color="error"
              onClick={() =>
                setConfirm({
                  title: "Delete event",
                  message: `Delete "${event.name}"? Its dishes and timeline go with it.`,
                  action: () => deleteEventMutation.mutate(),
                })
              }
              disabled={deleteEventMutation.isPending}
            >
              Delete Event
            </Button>
          </Box>
        </Box>
        {(saveSlotMutation.error || removeSlotMutation.error || deleteEventMutation.error) && (
          <Alert severity="error" sx={{ mt: 2 }}>
            {
              ((saveSlotMutation.error ??
                removeSlotMutation.error ??
                deleteEventMutation.error) as Error).message
            }
          </Alert>
        )}
      </Paper>

      <Paper sx={{ p: 3 }}>
        <Typography variant="h5" gutterBottom>
          Dishes
        </Typography>
        {rows.length === 0 ? (
          <Typography color="text.secondary">
            No dishes yet — add a recipe or a free-form slot.
          </Typography>
        ) : (
          <TableContainer>
            <Table size="small">
              <TableHead>
                <TableRow>
                  <TableCell>Serve At</TableCell>
                  <TableCell>Meal</TableCell>
                  <TableCell>Recipe</TableCell>
                  <TableCell>Steps</TableCell>
                  <TableCell>Servings</TableCell>
                  <TableCell>Notes</TableCell>
                  <TableCell>Actions</TableCell>
                </TableRow>
              </TableHead>
              <TableBody>
                {rows.map((r) => (
                  <Fragment key={r.eventRecipeID}>
                    <TableRow>
                      <TableCell>{hhmmOf(r.targetTime)}</TableCell>
                      <TableCell>{r.mealType}</TableCell>
                      <TableCell>
                        {r.recipeID ? (
                          <RecipeCardButton recipeId={r.recipeID}>
                            {recipeName(r)}
                          </RecipeCardButton>
                        ) : (
                          recipeName(r) ?? <em>Free-form</em>
                        )}
                        <AllergyWarningChip warnings={r.allergyWarnings} sx={{ ml: 1 }} />
                      </TableCell>
                      <TableCell>
                        <Button
                          size="small"
                          onClick={() =>
                            setExpandedSlot(
                              expandedSlot === r.eventRecipeID ? null : r.eventRecipeID
                            )
                          }
                        >
                          {(r.steps ?? []).length}
                          {expandedSlot === r.eventRecipeID ? " ▲" : " ▼"}
                        </Button>
                      </TableCell>
                      <TableCell>
                        {r.servings ?? "—"}
                        {r.scalingFactor !== 1 && r.baseServings != null && (
                          <Typography
                            component="span"
                            variant="caption"
                            color="text.secondary"
                            sx={{ display: "block" }}
                          >
                            scaled ×{fmtQty(r.scalingFactor)} — recipe serves{" "}
                            {r.baseServings}
                          </Typography>
                        )}
                      </TableCell>
                      <TableCell>{r.notes ?? ""}</TableCell>
                      <TableCell>
                        <IconButton size="small" aria-label="Edit" onClick={() => openEdit(r)}>
                          <EditIcon fontSize="small" />
                        </IconButton>
                        <IconButton
                          size="small"
                          aria-label="Delete"
                          onClick={() =>
                            setConfirm({
                              title: "Remove dish",
                              message: `Remove ${recipeName(r) ?? "this free-form dish"} from the event?`,
                              action: () =>
                                removeSlotMutation.mutate(r.eventRecipeID),
                            })
                          }
                        >
                          <DeleteIcon fontSize="small" />
                        </IconButton>
                      </TableCell>
                    </TableRow>
                    {expandedSlot === r.eventRecipeID && (
                      <TableRow>
                        <TableCell colSpan={7} sx={{ backgroundColor: "action.hover" }}>
                          <SlotSteps
                            slot={r}
                            onAdd={() => openStepCreate(r)}
                            onEdit={(s) => openStepEdit(r, s)}
                            onRemove={(s) =>
                              setConfirm({
                                title: "Delete step",
                                message: `Delete step ${s.stepNumber} "${s.instruction}"?`,
                                action: () =>
                                  removeStepMutation.mutate(s.eventRecipeStepID),
                              })
                            }
                            onSync={() =>
                              setConfirm({
                                title: "Sync from recipe",
                                message:
                                  "Re-copy the linked recipe's steps and ingredients? Edits to this slot's copies will be lost.",
                                confirmLabel: "Sync",
                                action: () =>
                                  syncStepsMutation.mutate(r.eventRecipeID),
                              })
                            }
                          />
                          <Divider sx={{ my: 1 }} />
                          <SlotItems
                            slot={r}
                            onAdd={() => openItemCreate(r)}
                            onEdit={(i) => openItemEdit(r, i)}
                            onRemove={(i) =>
                              setConfirm({
                                title: "Delete ingredient",
                                message: `Remove ${i.itemName ?? `item ${i.itemID}`} from this dish?`,
                                action: () =>
                                  removeItemMutation.mutate(i.eventRecipeItemID),
                              })
                            }
                          />
                        </TableCell>
                      </TableRow>
                    )}
                  </Fragment>
                ))}
              </TableBody>
            </Table>
          </TableContainer>
        )}
      </Paper>

      <Paper sx={{ p: 3 }}>
        <Box sx={{ display: "flex", justifyContent: "space-between", alignItems: "center", mb: 1 }}>
          <Typography variant="h5">Timeline</Typography>
          <Box sx={{ display: "flex", gap: 1 }}>
            {aiAvailable && showTimeline && timelineQuery.data && (
              <Button
                variant="outlined"
                onClick={() => suggestFixesMutation.mutate()}
                disabled={suggestFixesMutation.isPending}
              >
                {suggestFixesMutation.isPending ? "Thinking…" : "Suggest Fixes"}
              </Button>
            )}
            <Button
              variant="outlined"
              onClick={() => setShowTimeline((v) => !v)}
            >
              {showTimeline ? "Hide Timeline" : "Generate Timeline"}
            </Button>
          </Box>
        </Box>
        {suggestFixesMutation.error && (
          <Alert severity="error" sx={{ mb: 1 }}>
            {(suggestFixesMutation.error as Error).message}
          </Alert>
        )}
        {applyFixMutation.error && (
          <Alert severity="error" sx={{ mb: 1 }}>
            {(applyFixMutation.error as Error).message}
          </Alert>
        )}
        {fixes !== null && fixes.length === 0 && (
          <Alert severity="info" sx={{ mb: 1 }}>
            No scheduling conflicts to fix.
          </Alert>
        )}
        {fixes?.map((f, i) => (
          <Paper
            key={`${f.eventRecipeId}-${f.action}-${f.stepNumber ?? i}`}
            variant="outlined"
            sx={{
              p: 1.5,
              mb: 1,
              display: "flex",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 2,
            }}
          >
            <Box>
              <Typography variant="body2" sx={{ fontWeight: 600 }}>
                {fixLabel(f)}
              </Typography>
              <Typography variant="caption" color="text.secondary">
                {f.reason}
              </Typography>
            </Box>
            <Box sx={{ display: "flex", gap: 1, flexShrink: 0 }}>
              <Button
                size="small"
                variant="contained"
                onClick={() => applyFixMutation.mutate(f)}
                disabled={applyFixMutation.isPending}
              >
                Apply
              </Button>
              <Button
                size="small"
                onClick={() =>
                  setFixes((cur) => cur?.filter((x) => x !== f) ?? null)
                }
              >
                Dismiss
              </Button>
            </Box>
          </Paper>
        ))}
        {showTimeline && (
          <>
            {timelineQuery.isLoading && <CircularProgress size={24} />}
            {timelineQuery.error && (
              <Alert severity="error">{(timelineQuery.error as Error).message}</Alert>
            )}
            {timelineQuery.data && (
              <>
                {timelineQuery.data.warnings.map((w) => (
                  <Alert severity="warning" key={w} sx={{ mb: 1 }}>
                    {w}
                  </Alert>
                ))}
                {timelineQuery.data.recipes.length === 0 ? (
                  <Typography color="text.secondary">
                    No dishes to schedule yet.
                  </Typography>
                ) : (
                  timelineQuery.data.recipes.map((r) => (
                    <TimelineRecipeCard key={r.eventRecipeID} recipe={r} />
                  ))
                )}
              </>
            )}
          </>
        )}
      </Paper>

      <Dialog open={dialogOpen} onClose={() => setDialogOpen(false)} fullWidth maxWidth="sm">
        <DialogTitle>
          {form?.eventRecipeID === null ? "Add Dish" : "Edit Dish"}
        </DialogTitle>
        <DialogContent>
          {form && (
            <>
              <RecipeAutocomplete
                size="medium"
                value={form.recipe}
                onChange={(v) =>
                  setForm({
                    ...form,
                    recipe: v,
                    recipeID: v?.recipeID ?? null,
                  })
                }
              />
              <FormControl fullWidth margin="dense">
                <InputLabel id="slot-meal-label">Meal</InputLabel>
                <Select
                  labelId="slot-meal-label"
                  label="Meal"
                  value={form.mealType}
                  onChange={(e) => setForm({ ...form, mealType: e.target.value })}
                >
                  {MEAL_TYPES.map((mt) => (
                    <MenuItem key={mt} value={mt}>
                      {mt}
                    </MenuItem>
                  ))}
                </Select>
              </FormControl>
              <TextField
                label="Serve At"
                type="time"
                fullWidth
                margin="dense"
                value={form.time}
                onChange={(e) => setForm({ ...form, time: e.target.value })}
                onBlur={() =>
                  setForm((f) =>
                    f ? { ...f, time: snapToSlot(f.time, slots) } : f
                  )
                }
                slotProps={{
                  htmlInput: { step: granularity * 60 },
                  inputLabel: { shrink: true },
                }}
                helperText={`Snaps to the event's ${granularity}-minute slots`}
              />
              <TextField
                label="Servings"
                type="number"
                fullWidth
                margin="dense"
                value={form.servings}
                onChange={(e) => setForm({ ...form, servings: e.target.value })}
              />
              <TextField
                label="Notes"
                fullWidth
                margin="dense"
                value={form.notes}
                onChange={(e) => setForm({ ...form, notes: e.target.value })}
              />
            </>
          )}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setDialogOpen(false)}>Cancel</Button>
          <Button
            variant="contained"
            onClick={() => form && saveSlotMutation.mutate(form)}
            disabled={saveSlotMutation.isPending || form?.time === ""}
          >
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={stepDialogOpen} onClose={() => setStepDialogOpen(false)} fullWidth maxWidth="sm">
        <DialogTitle>
          {stepForm?.eventRecipeStepID === null ? "Add Step" : "Edit Step"}
        </DialogTitle>
        <DialogContent>
          {stepForm && (
            <>
              <TextField
                label="Instruction"
                fullWidth
                margin="dense"
                value={stepForm.instruction}
                onChange={(e) => setStepForm({ ...stepForm, instruction: e.target.value })}
              />
              <TextField
                label="Duration (minutes)"
                type="number"
                fullWidth
                margin="dense"
                value={stepForm.durationMinutes}
                onChange={(e) => setStepForm({ ...stepForm, durationMinutes: e.target.value })}
              />
              <FormControl fullWidth margin="dense">
                <InputLabel id="step-type-label">Type</InputLabel>
                <Select
                  labelId="step-type-label"
                  label="Type"
                  value={stepForm.stepType}
                  onChange={(e) => setStepForm({ ...stepForm, stepType: e.target.value })}
                >
                  <MenuItem value="">
                    <em>None</em>
                  </MenuItem>
                  {STEP_TYPES.map((t) => (
                    <MenuItem key={t} value={t}>
                      {t}
                    </MenuItem>
                  ))}
                </Select>
              </FormControl>
              {stepDialogDeps.length > 0 && (
                <FormControl fullWidth margin="dense">
                  <InputLabel id="step-depends-label">After step</InputLabel>
                  <Select
                    labelId="step-depends-label"
                    label="After step"
                    value={stepForm.dependsOnStepNumber}
                    onChange={(e) =>
                      setStepForm({ ...stepForm, dependsOnStepNumber: e.target.value })
                    }
                  >
                    <MenuItem value="">
                      <em>None</em>
                    </MenuItem>
                    {stepDialogDeps.map((n) => (
                      <MenuItem key={n} value={String(n)}>
                        Step {n}
                      </MenuItem>
                    ))}
                  </Select>
                </FormControl>
              )}
              <TextField
                label="Appliance"
                fullWidth
                margin="dense"
                value={stepForm.appliance}
                onChange={(e) => setStepForm({ ...stepForm, appliance: e.target.value })}
              />
              <FormControlLabel
                control={
                  <Checkbox
                    checked={stepForm.isPassive}
                    onChange={(e) => setStepForm({ ...stepForm, isPassive: e.target.checked })}
                  />
                }
                label="Hands-off (runs unattended)"
              />
            </>
          )}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setStepDialogOpen(false)}>Cancel</Button>
          <Button
            variant="contained"
            onClick={() => stepForm && saveStepMutation.mutate(stepForm)}
            disabled={saveStepMutation.isPending || stepForm?.instruction.trim() === ""}
          >
            Save
          </Button>
        </DialogActions>
      </Dialog>

      <Dialog open={itemDialogOpen} onClose={() => setItemDialogOpen(false)} fullWidth maxWidth="sm">
        <DialogTitle>
          {itemForm?.eventRecipeItemID === null ? "Add Ingredient" : "Edit Ingredient"}
        </DialogTitle>
        <DialogContent>
          {itemForm && (
            <>
              <Autocomplete
                options={itemSearchQuery.data ?? []}
                getOptionLabel={(item) => item?.name ?? ""}
                isOptionEqualToValue={(option, value) => option?.itemID === value?.itemID}
                inputValue={itemSearch}
                onInputChange={(_, value) => setItemSearch(value)}
                value={itemForm.item}
                onChange={(_, value) => {
                  setItemForm({ ...itemForm, item: value });
                  if (value) void api.recordSelection("item", value.itemID);
                }}
                filterOptions={(options) => options}
                loading={itemSearchQuery.isLoading}
                noOptionsText={
                  debouncedItemSearch.length < 2 ? "Type at least 2 characters" : "No items found"
                }
                renderInput={(params) => (
                  <TextField {...params} label="Item" margin="dense" />
                )}
              />
              <TextField
                label="Quantity (per recipe serving)"
                type="number"
                fullWidth
                margin="dense"
                value={itemForm.quantity}
                onChange={(e) => setItemForm({ ...itemForm, quantity: e.target.value })}
                helperText="The base amount — it is multiplied by the slot's servings ÷ recipe servings when displayed."
              />
              <TextField
                label="Unit"
                fullWidth
                margin="dense"
                value={itemForm.unit}
                onChange={(e) => setItemForm({ ...itemForm, unit: e.target.value })}
                helperText='Name or abbreviation, e.g. "cup", "g", "each"'
              />
              <TextField
                label="Notes"
                fullWidth
                margin="dense"
                value={itemForm.notes}
                onChange={(e) => setItemForm({ ...itemForm, notes: e.target.value })}
              />
              <FormControlLabel
                control={
                  <Checkbox
                    checked={itemForm.isOptional}
                    onChange={(e) => setItemForm({ ...itemForm, isOptional: e.target.checked })}
                  />
                }
                label="Optional"
              />
            </>
          )}
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setItemDialogOpen(false)}>Cancel</Button>
          <Button
            variant="contained"
            onClick={() => itemForm && saveItemMutation.mutate(itemForm)}
            disabled={
              saveItemMutation.isPending ||
              (itemForm?.item?.itemID ?? itemForm?.itemID ?? 0) === 0 ||
              itemForm?.quantity.trim() === "" ||
              itemForm?.unit.trim() === ""
            }
          >
            Save
          </Button>
        </DialogActions>
      </Dialog>
      <ConfirmDialog
        open={confirm !== null}
        title={confirm?.title ?? ""}
        message={confirm?.message ?? ""}
        confirmLabel={confirm?.confirmLabel ?? "Delete"}
        destructive={confirm?.destructive ?? true}
        onConfirm={() => {
          confirm?.action();
          setConfirm(null);
        }}
        onClose={() => setConfirm(null)}
      />
      <Divider />
    </Box>
  );
}

// SlotSteps lists a slot's snapshot steps with per-event edit actions.
// These rows live on the event slot — edits never reach the shared recipe.
function SlotSteps({
  slot,
  onAdd,
  onEdit,
  onRemove,
  onSync,
}: {
  slot: EventRecipe;
  onAdd: () => void;
  onEdit: (step: EventRecipeStep) => void;
  onRemove: (step: EventRecipeStep) => void;
  onSync: () => void;
}) {
  const steps = slot.steps ?? [];
  return (
    <Box sx={{ py: 1 }}>
      <Box sx={{ display: "flex", justifyContent: "space-between", alignItems: "center", mb: 1 }}>
        <Typography variant="subtitle2">
          Event-specific steps{slot.recipeID ? " (copied from recipe — edits stay on this event)" : ""}
        </Typography>
        <Box sx={{ display: "flex", gap: 1 }}>
          {slot.recipeID != null && (
            <Button size="small" onClick={onSync}>
              Sync from recipe
            </Button>
          )}
          <Button size="small" variant="outlined" onClick={onAdd}>
            Add step
          </Button>
        </Box>
      </Box>
      {steps.length === 0 ? (
        <Typography color="text.secondary" variant="body2">
          No steps yet — add steps to include this dish in the timeline.
        </Typography>
      ) : (
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>#</TableCell>
              <TableCell>Instruction</TableCell>
              <TableCell>Duration</TableCell>
              <TableCell>Type</TableCell>
              <TableCell>Appliance</TableCell>
              <TableCell>Flags</TableCell>
              <TableCell>Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {steps.map((s) => (
              <TableRow key={s.eventRecipeStepID}>
                <TableCell>{s.stepNumber}</TableCell>
                <TableCell>{s.instruction}</TableCell>
                <TableCell>
                  {s.durationMinutes != null ? `${s.durationMinutes} min` : "—"}
                </TableCell>
                <TableCell>{s.stepType ?? "—"}</TableCell>
                <TableCell>{s.appliance ?? "—"}</TableCell>
                <TableCell>{s.isPassive ? "hands-off" : ""}</TableCell>
                <TableCell>
                  <IconButton size="small" aria-label="Edit step" onClick={() => onEdit(s)}>
                    <EditIcon fontSize="small" />
                  </IconButton>
                  <IconButton
                    size="small"
                    aria-label="Delete step"
                    onClick={() => onRemove(s)}
                  >
                    <DeleteIcon fontSize="small" />
                  </IconButton>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Box>
  );
}

// SlotItems lists a slot's ingredient snapshot with quantities scaled by
// the slot's servings ÷ the recipe's frozen base servings. These rows
// live on the event slot — edits never reach the shared recipe.
function SlotItems({
  slot,
  onAdd,
  onEdit,
  onRemove,
}: {
  slot: EventRecipe;
  onAdd: () => void;
  onEdit: (item: EventRecipeItem) => void;
  onRemove: (item: EventRecipeItem) => void;
}) {
  const items = [...(slot.items ?? [])].sort((a, b) => a.displayOrder - b.displayOrder);
  let note = "";
  if (slot.baseServings != null) {
    note = ` — scaled for ${slot.servings ?? "—"} servings (recipe makes ${slot.baseServings})`;
  } else if (slot.recipeID) {
    note = " (copied from recipe — edits stay on this event)";
  }
  return (
    <Box sx={{ py: 1 }}>
      <Box sx={{ display: "flex", justifyContent: "space-between", alignItems: "center", mb: 1 }}>
        <Typography variant="subtitle2">Ingredients{note}</Typography>
        <Button size="small" variant="outlined" onClick={onAdd}>
          Add ingredient
        </Button>
      </Box>
      {items.length === 0 ? (
        <Typography color="text.secondary" variant="body2">
          No ingredients yet.
        </Typography>
      ) : (
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>Item</TableCell>
              <TableCell align="right">Qty</TableCell>
              <TableCell>Unit</TableCell>
              <TableCell>Section</TableCell>
              <TableCell>Notes</TableCell>
              <TableCell>Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {items.map((i) => (
              <TableRow key={i.eventRecipeItemID}>
                <TableCell>
                  {i.itemName ?? `Item ${i.itemID}`}
                  {i.isOptional && (
                    <Typography component="span" variant="caption" color="text.secondary">
                      {" "}(optional)
                    </Typography>
                  )}
                </TableCell>
                <TableCell align="right">
                  {fmtQty(i.quantity)}
                  {i.quantity !== i.baseQuantity && (
                    <Typography
                      component="span"
                      variant="caption"
                      color="text.secondary"
                      sx={{ display: "block" }}
                    >
                      {fmtQty(i.baseQuantity)} base
                    </Typography>
                  )}
                </TableCell>
                <TableCell>{i.unit}</TableCell>
                <TableCell>{i.section ?? "—"}</TableCell>
                <TableCell>{i.notes ?? ""}</TableCell>
                <TableCell>
                  <IconButton size="small" aria-label="Edit ingredient" onClick={() => onEdit(i)}>
                    <EditIcon fontSize="small" />
                  </IconButton>
                  <IconButton
                    size="small"
                    aria-label="Delete ingredient"
                    onClick={() => onRemove(i)}
                  >
                    <DeleteIcon fontSize="small" />
                  </IconButton>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Box>
  );
}

function TimelineRecipeCard({ recipe }: { recipe: EventTimelineRecipe }) {
  return (
    <Box sx={{ mb: 2 }}>
      <Typography variant="h6">
        {recipe.name}
        <Typography component="span" color="text.secondary" sx={{ ml: 1 }}>
          serve {hhmmOf(recipe.targetTime)}
          {recipe.startBy && ` · start by ${hhmmOf(recipe.startBy)}`}
        </Typography>
      </Typography>
      {recipe.warnings
        // The unschedulable line below already explains "no recipe steps" —
        // skip the matching banner so the two don't say the same thing.
        .filter((w) => !recipe.unschedulable || !/no recipe steps/i.test(w))
        .map((w) => (
          <Alert severity="warning" key={w} sx={{ my: 1 }}>
            {w}
          </Alert>
        ))}
      {recipe.unschedulable ? (
        <Typography color="text.secondary">
          This dish cannot be scheduled (no recipe steps).
        </Typography>
      ) : (
        <TableContainer>
          <Table size="small">
            <TableHead>
              <TableRow>
                <TableCell>Start</TableCell>
                <TableCell>End</TableCell>
                <TableCell>Step</TableCell>
                <TableCell>Appliance</TableCell>
                <TableCell>Flags</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {recipe.steps.map((s) => (
                <TableRow
                  key={s.stepNumber}
                  sx={s.conflicts.length > 0 ? { backgroundColor: "error.light" } : undefined}
                >
                  <TableCell>{hhmmOf(s.startTime)}</TableCell>
                  <TableCell>{hhmmOf(s.endTime)}</TableCell>
                  <TableCell>
                    {s.stepNumber}. {s.instruction}
                    {s.stepType && (
                      <Typography component="span" color="text.secondary">
                        {" "}({s.stepType})
                      </Typography>
                    )}
                  </TableCell>
                  <TableCell>{s.appliance ?? "—"}</TableCell>
                  <TableCell>
                    {s.estimated && "est. "}
                    {s.isPassive && "hands-off "}
                    {s.conflicts.length > 0 && (
                      <Typography component="span" color="error">
                        conflict
                      </Typography>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </TableContainer>
      )}
    </Box>
  );
}
