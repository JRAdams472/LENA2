"use client";

import { useState } from "react";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Paper from "@mui/material/Paper";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import type { Recipe, RecipeEditProposal } from "@/lib/types";

// ProposalReviewSection renders the admin's review surface for member
// edit proposals (LEN-258) on the canonical recipe's detail page. The
// diff is computed client-side against the canonical content — the
// payload is full-content, but reviewers think in changes.

interface ItemKey {
  itemId: number | null;
  ingredientId: number | null;
}

function itemKey(k: ItemKey): string {
  return k.itemId != null ? `item-${k.itemId}` : `ing-${k.ingredientId ?? 0}`;
}

interface DiffLine {
  kind: "added" | "removed" | "changed";
  text: string;
}

function fmtQty(qty: number, unit: string): string {
  return `${qty} ${unit}`.trim();
}

export function diffProposal(
  proposal: RecipeEditProposal,
  canonical: Recipe,
): DiffLine[] {
  const lines: DiffLine[] = [];
  const canonItems = new Map(
    (canonical.recipeItems ?? []).map((i) => [itemKey({ itemId: i.itemID, ingredientId: i.ingredientID ?? null }), i]),
  );
  const seen = new Set<string>();
  for (const pi of proposal.items) {
    const key = itemKey(pi);
    seen.add(key);
    const canon = canonItems.get(key);
    const proposed = fmtQty(pi.quantity, pi.unitName);
    if (!canon) {
      lines.push({ kind: "added", text: `+ ${pi.displayName}: ${proposed}` });
    } else {
      const current = fmtQty(canon.quantity, canon.unitOfMeasure ?? "");
      if (current !== proposed) {
        lines.push({ kind: "changed", text: `~ ${pi.displayName}: ${current} → ${proposed}` });
      }
      if ((canon.notes ?? "") !== (pi.notes ?? "") && pi.notes) {
        lines.push({ kind: "changed", text: `~ ${pi.displayName} notes: ${pi.notes}` });
      }
    }
  }
  for (const [key, canon] of canonItems) {
    if (!seen.has(key)) {
      const name = canon.itemName ?? canon.ingredientName ?? "unknown";
      lines.push({ kind: "removed", text: `− ${name}` });
    }
  }
  const canonSteps = new Map(
    (canonical.recipeSteps ?? []).map((s) => [s.stepNumber, s]),
  );
  const seenSteps = new Set<number>();
  for (const ps of proposal.steps) {
    seenSteps.add(ps.stepNumber);
    const canon = canonSteps.get(ps.stepNumber);
    if (!canon) {
      lines.push({ kind: "added", text: `+ step ${ps.stepNumber}: ${ps.instruction}` });
    } else if (canon.instruction !== ps.instruction) {
      lines.push({ kind: "changed", text: `~ step ${ps.stepNumber}: "${canon.instruction}" → "${ps.instruction}"` });
    }
  }
  for (const [num] of canonSteps) {
    if (!seenSteps.has(num)) {
      lines.push({ kind: "removed", text: `− step ${num} removed` });
    }
  }
  if (proposal.name !== canonical.recipeName) {
    lines.push({ kind: "changed", text: `~ name: "${canonical.recipeName}" → "${proposal.name}"` });
  }
  if ((proposal.description ?? "") !== (canonical.description ?? "")) {
    lines.push({ kind: "changed", text: `~ description updated` });
  }
  if ((proposal.servings ?? null) !== (canonical.servings ?? null)) {
    lines.push({ kind: "changed", text: `~ servings: ${canonical.servings ?? "—"} → ${proposal.servings ?? "—"}` });
  }
  return lines;
}

export default function ProposalReviewSection({
  proposals,
  canonical,
  onApprove,
  onReject,
  approving,
  rejecting,
  error,
}: {
  proposals: RecipeEditProposal[];
  canonical: Recipe;
  onApprove: (id: number) => void;
  onReject: (id: number, reason: string) => void;
  approving: boolean;
  rejecting: boolean;
  error: Error | null;
}) {
  const [rejectingId, setRejectingId] = useState<number | null>(null);
  const [reason, setReason] = useState("");

  if (proposals.length === 0) return null;

  return (
    <Paper variant="outlined" sx={{ p: 2, mt: 2 }}>
      <Typography variant="h6" gutterBottom>
        Edit proposals awaiting review
      </Typography>
      {error && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {error.message}
        </Alert>
      )}
      {proposals.map((p) => {
        const diff = diffProposal(p, canonical);
        return (
          <Box key={p.id} sx={{ mb: 2, pb: 2, borderBottom: "1px solid", borderColor: "divider" }}>
            <Typography variant="subtitle2">
              Proposed {new Date(p.createdAt).toLocaleString()}
            </Typography>
            {p.note && (
              <Typography variant="body2" sx={{ mt: 0.5, fontStyle: "italic" }}>
                &ldquo;{p.note}&rdquo;
              </Typography>
            )}
            {diff.length === 0 ? (
              <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>
                No content changes from the current recipe.
              </Typography>
            ) : (
              <Box component="ul" sx={{ mt: 1, mb: 1, pl: 2 }}>
                {diff.map((line, i) => (
                  <Typography
                    component="li"
                    variant="body2"
                    key={i}
                    sx={{
                      color:
                        line.kind === "added"
                          ? "success.main"
                          : line.kind === "removed"
                            ? "error.main"
                            : "text.primary",
                    }}
                  >
                    {line.text}
                  </Typography>
                ))}
              </Box>
            )}
            <Box sx={{ display: "flex", gap: 1, alignItems: "center", flexWrap: "wrap" }}>
              <Button
                size="small"
                variant="contained"
                color="success"
                disabled={approving}
                onClick={() => onApprove(p.id)}
              >
                Approve — apply to recipe
              </Button>
              {rejectingId === p.id ? (
                <>
                  <TextField
                    size="small"
                    label="Rejection reason"
                    value={reason}
                    onChange={(e) => setReason(e.target.value)}
                    sx={{ minWidth: 240 }}
                  />
                  <Button
                    size="small"
                    variant="contained"
                    color="error"
                    disabled={reason.trim() === "" || rejecting}
                    onClick={() => onReject(p.id, reason.trim())}
                  >
                    Confirm rejection
                  </Button>
                  <Button size="small" onClick={() => setRejectingId(null)}>
                    Cancel
                  </Button>
                </>
              ) : (
                <Button
                  size="small"
                  variant="outlined"
                  color="error"
                  onClick={() => {
                    setRejectingId(p.id);
                    setReason("");
                  }}
                >
                  Reject
                </Button>
              )}
            </Box>
          </Box>
        );
      })}
    </Paper>
  );
}
