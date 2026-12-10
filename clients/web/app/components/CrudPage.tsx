"use client";

import { useEffect, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import Box from "@mui/material/Box";
import FormControl from "@mui/material/FormControl";
import FormControlLabel from "@mui/material/FormControlLabel";
import InputLabel from "@mui/material/InputLabel";
import MenuItem from "@mui/material/MenuItem";
import Select from "@mui/material/Select";
import Switch from "@mui/material/Switch";
import TextField from "@mui/material/TextField";
import { PagedResult } from "@/lib/types";
import DataTable from "./DataTable";
import CrudDialog, { FieldDef } from "./CrudDialog";
import ConfirmDialog from "./ConfirmDialog";

interface FilterDef<T> {
  label: string;
  optionsFn: () => Promise<{ id: number; name: string }[]>;
  filterFn: (id: number) => Promise<T[]>;
}

interface CrudPageProps<T extends object> {
  title: string;
  queryKey: string[];
  listFn?: () => Promise<T[]>;
  pagedListFn?: (page: number, pageSize: number) => Promise<PagedResult<T>>;
  activeOnlyFn?: () => Promise<T[]>;
  // Server-side text search — required for paged catalogs too large to
  // browse (e.g. ~9k brands): results replace the paged list un-paginated.
  searchFn?: (term: string) => Promise<T[]>;
  filterBy?: FilterDef<T>;
  fields: FieldDef<T>[];
  // Table columns when they should differ from the dialog's form fields
  // (e.g. show item/nutrient names while the form keeps ID inputs).
  tableFields?: FieldDef<T>[];
  createFn: (row: Record<string, unknown>) => Promise<unknown>;
  updateFn: (row: Record<string, unknown>) => Promise<unknown>;
  deleteFn: (row: T) => Promise<unknown>;
  prepareForEdit?: (row: T) => Record<string, unknown>;
}

export default function CrudPage<T extends object>({
  title,
  queryKey,
  listFn,
  pagedListFn,
  activeOnlyFn,
  searchFn,
  filterBy,
  fields,
  tableFields,
  createFn,
  updateFn,
  deleteFn,
  prepareForEdit,
}: CrudPageProps<T>) {
  const queryClient = useQueryClient();
  const [dialogOpen, setDialogOpen] = useState(false);
  const [dialogData, setDialogData] = useState<Record<string, unknown>>({});
  const [isCreate, setIsCreate] = useState(false);
  const [activeOnly, setActiveOnly] = useState(false);
  const [filterId, setFilterId] = useState<string>("");
  const [dialogError, setDialogError] = useState<Error | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<T | null>(null);
  const [tableError, setTableError] = useState<Error | null>(null);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");

  useEffect(() => {
    const t = setTimeout(() => setDebouncedSearch(search.trim()), 300);
    return () => clearTimeout(t);
  }, [search]);
  const searching = !!searchFn && debouncedSearch !== "";

  const listQuery = useQuery<T[] | PagedResult<T>>({
    queryKey: [...queryKey, activeOnly, filterId, debouncedSearch, ...(pagedListFn ? [page, pageSize] : [])],
    queryFn: () => {
      if (activeOnly && activeOnlyFn) return activeOnlyFn();
      if (filterBy && filterId) return filterBy.filterFn(Number(filterId));
      if (searching) return searchFn!(debouncedSearch);
      if (pagedListFn) return pagedListFn(page, pageSize);
      return listFn!();
    },
    placeholderData: (prev) => prev,
  });

  const optionsQuery = useQuery<{ id: number; name: string }[]>({
    queryKey: [filterBy?.label ?? "filter-options"],
    queryFn: () => filterBy?.optionsFn() ?? Promise.resolve([]),
    enabled: !!filterBy,
  });

  // If the list is mid-fetch, an invalidation refetch dedupes to that
  // request and its pre-mutation result lands as the "fresh" data — the
  // row never updates (create/delete races while the page is loading).
  // Cancel first so the invalidation starts a genuinely new fetch.
  const refreshList = async () => {
    await queryClient.cancelQueries({ queryKey });
    await queryClient.invalidateQueries({ queryKey });
  };

  const createMutation = useMutation({
    mutationFn: createFn,
    onSuccess: () => {
      setDialogError(null);
      setDialogOpen(false);
      void refreshList();
    },
    onError: (err: unknown) => setDialogError(err as Error),
  });

  const updateMutation = useMutation({
    mutationFn: updateFn,
    onSuccess: () => {
      setDialogError(null);
      setDialogOpen(false);
      void refreshList();
    },
    onError: (err: unknown) => setDialogError(err as Error),
  });

  const deleteMutation = useMutation({
    mutationFn: deleteFn,
    onSuccess: () => {
      setTableError(null);
      void refreshList();
    },
    onError: (err: unknown) => setTableError(err as Error),
  });

  const data = listQuery.data;
  const isPaged = !!data && !Array.isArray(data);
  const rows = isPaged ? (data as PagedResult<T>).items : (data as T[] | undefined) ?? [];

  const handleCreate = () => {
    setIsCreate(true);
    setDialogData({});
    setDialogError(null);
    setDialogOpen(true);
  };

  const handleEdit = (row: T) => {
    setIsCreate(false);
    setDialogError(null);
    setDialogData(
      prepareForEdit
        ? prepareForEdit(row)
        : { ...(row as Record<string, unknown>) }
    );
    setDialogOpen(true);
  };

  const handleDelete = (row: T) => {
    setTableError(null);
    setDeleteTarget(row);
  };

  const handleConfirmDelete = () => {
    if (deleteTarget) deleteMutation.mutate(deleteTarget);
    setDeleteTarget(null);
  };

  const handleSave = (values: Record<string, unknown>) => {
    if (isCreate) {
      createMutation.mutate(values);
    } else {
      updateMutation.mutate(values);
    }
  };

  const handleClose = () => {
    setDialogError(null);
    setDialogOpen(false);
  };

  return (
    <Box>
      {searchFn && (
        <TextField
          label="Search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          size="small"
          fullWidth
          sx={{ mb: 2 }}
        />
      )}

      {filterBy && (
        <FormControl fullWidth sx={{ mb: 2 }}>
          <InputLabel>{filterBy.label}</InputLabel>
          <Select
            value={filterId}
            onChange={(e) => setFilterId(e.target.value)}
            label={filterBy.label}
          >
            <MenuItem value="">All</MenuItem>
            {optionsQuery.data?.map((o) => (
              <MenuItem key={o.id} value={String(o.id)}>
                {o.name}
              </MenuItem>
            ))}
          </Select>
        </FormControl>
      )}

      {activeOnlyFn && (
        <FormControlLabel
          control={
            <Switch
              checked={activeOnly}
              onChange={(e) => setActiveOnly(e.target.checked)}
            />
          }
          label="Active only"
          sx={{ mb: 2, display: "block" }}
        />
      )}

      <DataTable
        title={title}
        rows={rows}
        fields={tableFields ?? fields}
        isLoading={listQuery.isLoading}
        error={tableError || (listQuery.error as Error | null)}
        onCreate={handleCreate}
        onEdit={handleEdit}
        onDelete={handleDelete}
        pagination={
          isPaged && !searching
            ? {
                pageNumber: page,
                pageSize,
                totalCount: (data as PagedResult<T>).totalCount,
                totalPages: (data as PagedResult<T>).totalPages,
                onPageChange: setPage,
                onPageSizeChange: (newSize) => { setPageSize(newSize); setPage(1); },
              }
            : undefined
        }
      />

      <CrudDialog
        open={dialogOpen}
        title={isCreate ? `Create ${title}` : `Edit ${title}`}
        fields={fields}
        values={dialogData}
        error={dialogError}
        saving={createMutation.isPending || updateMutation.isPending}
        onClose={handleClose}
        onSave={handleSave}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title={`Delete ${title}`}
        message={`Delete this ${title.toLowerCase()}? This cannot be undone.`}
        confirmLabel="Delete"
        destructive
        busy={deleteMutation.isPending}
        onConfirm={handleConfirmDelete}
        onClose={() => setDeleteTarget(null)}
      />
    </Box>
  );
}
