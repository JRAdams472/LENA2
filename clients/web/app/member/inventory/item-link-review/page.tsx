"use client";

import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Autocomplete from "@mui/material/Autocomplete";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Chip from "@mui/material/Chip";
import CircularProgress from "@mui/material/CircularProgress";
import Paper from "@mui/material/Paper";
import Popover from "@mui/material/Popover";
import Table from "@mui/material/Table";
import TableBody from "@mui/material/TableBody";
import TableCell from "@mui/material/TableCell";
import TableContainer from "@mui/material/TableContainer";
import TableHead from "@mui/material/TableHead";
import TableRow from "@mui/material/TableRow";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import { api } from "@/lib/api";
import { Ingredient, ItemLinkReview } from "@/lib/types";
import AdminGate from "@/app/components/AdminGate";

const reasonLabel = (reason: string) => {
  switch (reason) {
    case "weak_evidence":
      return "Weak evidence";
    case "ambiguous_candidates":
      return "Ambiguous candidates";
    case "statement_first_needs_review":
      return "Statement-dominant";
    default:
      return reason;
  }
};

// The P5 linking review queue: rows the deterministic linker refused to
// decide. Accepting a candidate writes the catalog link with admin
// provenance; Correct picks any catalog ingredient beyond the candidates;
// Dismiss marks the row not-linkable. Nothing here is permanent — a
// future linker run can re-queue a dismissed row if its evidence changes.
function ItemLinkReviewContent() {
  const queryClient = useQueryClient();
  const [notice, setNotice] = useState<string | null>(null);
  const [correctAnchor, setCorrectAnchor] = useState<{
    row: ItemLinkReview;
    el: HTMLElement;
  } | null>(null);
  const [correctInput, setCorrectInput] = useState("");
  const [correctPick, setCorrectPick] = useState<Ingredient | null>(null);

  const queueQuery = useQuery({
    queryKey: ["item-link-reviews"],
    queryFn: () => api.getItemLinkReviews(),
  });

  const correctSearchQuery = useQuery({
    queryKey: ["ingredient-search", correctInput],
    queryFn: () => api.getIngredients(1, 15, correctInput || undefined),
    enabled: correctAnchor != null,
  });

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["item-link-reviews"] });
  };

  const resolveMutation = useMutation({
    mutationFn: ({ itemId, ingredientId }: { itemId: number; ingredientId: number | null }) =>
      api.resolveItemLinkReview(itemId, ingredientId),
    onSuccess: (_data, vars) => {
      setNotice(
        vars.ingredientId == null
          ? "Row dismissed as not-linkable."
          : "Link written with admin provenance."
      );
      setCorrectAnchor(null);
      setCorrectPick(null);
      setCorrectInput("");
      refresh();
    },
  });

  const rows = useMemo(() => queueQuery.data ?? [], [queueQuery.data]);
  const err = queueQuery.error ?? resolveMutation.error;

  return (
    <Box>
      <Typography variant="h5" sx={{ mb: 1 }}>
        Ingredient Link Review
      </Typography>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
        Catalog items the deterministic linker could not decide with high
        confidence. Accept writes the shared ingredient link under your
        admin provenance; dismiss means the product is not a single
        ingredient. Auto-applied links never touch rows a human has decided.
      </Typography>

      {err != null && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {(err as Error).message}
        </Alert>
      )}
      {notice != null && (
        <Alert severity="success" sx={{ mb: 2 }} onClose={() => setNotice(null)}>
          {notice}
        </Alert>
      )}

      {queueQuery.isPending ? (
        <CircularProgress />
      ) : rows.length === 0 ? (
        <Alert severity="info">
          The queue is empty — every catalog item is either linked or
          decided. Running the linker again may re-populate it.
        </Alert>
      ) : (
        <TableContainer component={Paper}>
          <Table size="small">
            <TableHead>
              <TableRow>
                <TableCell>Item</TableCell>
                <TableCell>Reason</TableCell>
                <TableCell>Candidates</TableCell>
                <TableCell align="right">Actions</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {rows.map((row) => (
                <TableRow key={row.itemId} hover>
                  <TableCell>
                    <Typography variant="body2">{row.itemName}</Typography>
                    {row.brandName !== "" && (
                      <Typography variant="caption" color="text.secondary">
                        {row.brandName}
                      </Typography>
                    )}
                  </TableCell>
                  <TableCell>
                    <Chip size="small" label={reasonLabel(row.reason)} variant="outlined" />
                  </TableCell>
                  <TableCell>
                    <Box sx={{ display: "flex", gap: 0.5, flexWrap: "wrap" }}>
                      {row.candidates.map((cand) => (
                        <Button
                          key={cand.ingredientId}
                          size="small"
                          variant="outlined"
                          disabled={resolveMutation.isPending}
                          onClick={() =>
                            resolveMutation.mutate({
                              itemId: row.itemId,
                              ingredientId: cand.ingredientId,
                            })
                          }
                        >
                          Accept {cand.name}
                        </Button>
                      ))}
                      {row.candidates.length === 0 && (
                        <Typography variant="caption" color="text.secondary">
                          no candidates
                        </Typography>
                      )}
                    </Box>
                  </TableCell>
                  <TableCell align="right">
                    <Box sx={{ display: "flex", gap: 1, justifyContent: "flex-end" }}>
                      <Button
                        size="small"
                        onClick={(e) =>
                          setCorrectAnchor({ row, el: e.currentTarget as HTMLElement })
                        }
                      >
                        Correct…
                      </Button>
                      <Button
                        size="small"
                        disabled={resolveMutation.isPending}
                        onClick={() =>
                          resolveMutation.mutate({ itemId: row.itemId, ingredientId: null })
                        }
                      >
                        Dismiss
                      </Button>
                    </Box>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </TableContainer>
      )}

      <Popover
        open={correctAnchor != null}
        anchorEl={correctAnchor?.el}
        onClose={() => setCorrectAnchor(null)}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }}
      >
        <Box sx={{ p: 2, width: 360 }}>
          <Typography variant="subtitle2" sx={{ mb: 1 }}>
            Correct link for {correctAnchor?.row.itemName}
          </Typography>
          <Autocomplete
            options={correctSearchQuery.data?.items ?? []}
            getOptionLabel={(o) => o.name}
            inputValue={correctInput}
            onInputChange={(_e, v) => setCorrectInput(v)}
            value={correctPick}
            onChange={(_e, v) => setCorrectPick(v)}
            loading={correctSearchQuery.isFetching}
            renderInput={(params) => (
              <TextField {...params} size="small" label="Ingredient" autoFocus />
            )}
          />
          <Box sx={{ display: "flex", justifyContent: "flex-end", mt: 1.5 }}>
            <Button
              variant="contained"
              size="small"
              disabled={correctPick == null || resolveMutation.isPending}
              onClick={() => {
                if (correctAnchor != null && correctPick != null) {
                  resolveMutation.mutate({
                    itemId: correctAnchor.row.itemId,
                    ingredientId: correctPick.ingredientID,
                  });
                }
              }}
            >
              Write link
            </Button>
          </Box>
        </Box>
      </Popover>
    </Box>
  );
}

export default function ItemLinkReviewPage() {
  return (
    <AdminGate>
      <ItemLinkReviewContent />
    </AdminGate>
  );
}
