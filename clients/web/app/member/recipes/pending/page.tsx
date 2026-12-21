"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Chip from "@mui/material/Chip";
import CircularProgress from "@mui/material/CircularProgress";
import Link from "next/link";
import Table from "@mui/material/Table";
import TableBody from "@mui/material/TableBody";
import TableCell from "@mui/material/TableCell";
import TableContainer from "@mui/material/TableContainer";
import TableHead from "@mui/material/TableHead";
import TableRow from "@mui/material/TableRow";
import TablePagination from "@mui/material/TablePagination";
import Typography from "@mui/material/Typography";
import { api } from "@/lib/api";
import { useMe } from "@/app/auth/useMe";

const PAGE_SIZE = 25;

function statusChip(status: string) {
  switch (status) {
    case "ready":
      return <Chip color="success" size="small" label="Ready" />;
    case "reviewing":
      return <Chip color="warning" size="small" label="Reviewing" />;
    case "profanity":
      return <Chip color="error" size="small" label="Profanity" />;
    case "failed":
      return <Chip color="error" size="small" label="Failed" />;
    case "pending":
    case "processing":
    case "ocred":
    case "drafted":
      return <Chip color="info" size="small" label="Processing" />;
    default:
      return <Chip size="small" label={status} />;
  }
}

export default function PendingRecipesPage() {
  const { isAdmin, isLoading: meLoading } = useMe();
  const [page, setPage] = useState(0);

  const { data, isLoading, error } = useQuery({
    queryKey: ["pending-recipe-imports", page],
    queryFn: () => api.getPendingRecipeImports(page + 1, PAGE_SIZE),
    enabled: isAdmin,
    refetchInterval: 5000,
  });

  const submissions = useQuery({
    queryKey: ["pending-recipes", page],
    queryFn: () => api.getPendingRecipes(page + 1, PAGE_SIZE),
    enabled: isAdmin,
  });

  const proposals = useQuery({
    queryKey: ["pending-recipe-edit-proposals"],
    queryFn: api.getPendingRecipeEditProposals,
    enabled: isAdmin,
    refetchInterval: 5000,
  });

  if (meLoading) {
    return (
      <Box sx={{ display: "flex", justifyContent: "center", mt: 8 }}>
        <CircularProgress />
      </Box>
    );
  }

  if (!isAdmin) {
    return <Alert severity="error">Forbidden: this page requires the admin role.</Alert>;
  }

  return (
    <Box>
      <Typography variant="h5" gutterBottom>
        Pending Recipe Reviews
      </Typography>
      {error && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {error instanceof Error ? error.message : "Failed to load pending imports"}
        </Alert>
      )}
      <Typography variant="h6" sx={{ mt: 1, mb: 1 }}>
        Member submissions
      </Typography>
      {submissions.error && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {submissions.error instanceof Error
            ? submissions.error.message
            : "Failed to load member submissions"}
        </Alert>
      )}
      <TableContainer sx={{ mb: 4 }}>
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>Recipe</TableCell>
              <TableCell>Submitted</TableCell>
              <TableCell align="right">Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {(submissions.data?.items ?? []).map((r) => (
              <TableRow key={r.recipeID}>
                <TableCell>{r.recipeName}</TableCell>
                <TableCell>
                  {r.submittedAt ? new Date(r.submittedAt).toLocaleString() : "—"}
                </TableCell>
                <TableCell align="right">
                  <Button
                    size="small"
                    component={Link}
                    href={`/member/recipes/${r.recipeID}`}
                  >
                    Review
                  </Button>
                </TableCell>
              </TableRow>
            ))}
            {(submissions.data?.items.length ?? 0) === 0 && !submissions.isLoading && (
              <TableRow>
                <TableCell colSpan={3}>
                  <Typography color="text.secondary" variant="body2">
                    No member submissions waiting.
                  </Typography>
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </TableContainer>

      <Typography variant="h6" sx={{ mb: 1 }}>
        Edit proposals
      </Typography>
      <TableContainer sx={{ mb: 4 }}>
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>Recipe</TableCell>
              <TableCell>Note</TableCell>
              <TableCell>Proposed</TableCell>
              <TableCell align="right">Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {(proposals.data ?? []).map((p) => (
              <TableRow key={p.id}>
                <TableCell>{p.recipeName}</TableCell>
                <TableCell>{p.note || "—"}</TableCell>
                <TableCell>{new Date(p.createdAt).toLocaleString()}</TableCell>
                <TableCell align="right">
                  <Button
                    size="small"
                    component={Link}
                    href={`/member/recipes/${p.recipeId}`}
                  >
                    Review
                  </Button>
                </TableCell>
              </TableRow>
            ))}
            {(proposals.data?.length ?? 0) === 0 && !proposals.isLoading && (
              <TableRow>
                <TableCell colSpan={4}>
                  <Typography color="text.secondary" variant="body2">
                    No edit proposals waiting.
                  </Typography>
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </TableContainer>

      <Typography variant="h6" sx={{ mb: 1 }}>
        Scan imports
      </Typography>
      <TableContainer>
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>Filename</TableCell>
              <TableCell>Status</TableCell>
              <TableCell>Created</TableCell>
              <TableCell>Updated</TableCell>
              <TableCell align="right">Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {data?.items.map((ri) => (
              <TableRow key={ri.recipeImportID}>
                <TableCell>{ri.sourceFilename}</TableCell>
                <TableCell>{statusChip(ri.status)}</TableCell>
                <TableCell>{ri.createDate ? new Date(ri.createDate).toLocaleString() : "—"}</TableCell>
                <TableCell>{ri.lastUpdatedDate ? new Date(ri.lastUpdatedDate).toLocaleString() : "—"}</TableCell>
                <TableCell align="right">
                  <Button size="small" component={Link} href={`/member/recipes/pending/${ri.recipeImportID}`}>
                    Review
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </TableContainer>
      <TablePagination
        component="div"
        count={data?.totalCount ?? 0}
        page={page}
        onPageChange={(_e, newPage) => setPage(newPage)}
        rowsPerPage={PAGE_SIZE}
        rowsPerPageOptions={[PAGE_SIZE]}
      />
      {isLoading && (
        <Box sx={{ display: "flex", justifyContent: "center", mt: 2 }}>
          <CircularProgress size={24} />
        </Box>
      )}
    </Box>
  );
}
