"use client";

import { useEffect, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Autocomplete from "@mui/material/Autocomplete";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import Chip from "@mui/material/Chip";
import IconButton from "@mui/material/IconButton";
import FormControl from "@mui/material/FormControl";
import FormControlLabel from "@mui/material/FormControlLabel";
import InputLabel from "@mui/material/InputLabel";
import MenuItem from "@mui/material/MenuItem";
import Select from "@mui/material/Select";
import Switch from "@mui/material/Switch";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import { api, asEntity } from "@/lib/api";
import DataTable from "@/app/components/DataTable";
import ConfirmDialog from "@/app/components/ConfirmDialog";
import CrudDialog, { FieldDef } from "@/app/components/CrudDialog";
import QuantityDialog from "@/app/components/QuantityDialog";
import FavoriteToggle from "@/app/components/FavoriteToggle";
import AddIcon from "@mui/icons-material/Add";
import RemoveIcon from "@mui/icons-material/Remove";
import { Bottle, PagedResult } from "@/lib/types";
import { useMe } from "@/app/auth/useMe";

// Catalog attributes — admins write them via createBottle/updateBottle;
// members supply them through submitBottle (pending review). The FKs
// (type/country/region/vintage) render as pickers in extraFields.
const catalogFields = [
  { key: "vineyard", label: "Vineyard" },
  { key: "abv", label: "ABV", type: "number" as const },
  { key: "acidity", label: "Acidity", type: "number" as const },
  { key: "tanninLevel", label: "Tannin Level", type: "number" as const },
  { key: "body", label: "Body", type: "number" as const },
  { key: "sweetness", label: "Sweetness", type: "number" as const },
  { key: "oakIntegration", label: "Oak Integration", type: "boolean" as const },
  { key: "bottleSize", label: "Bottle Size" },
];

// Cellar fields — the household's holding, written via updateUserBottle.
// Empty values serialize as null, which clears the field server-side
// (quantity excepted: null is rejected, so empty stays untouched).
const cellarFields = [
  { key: "quantity", label: "Quantity", type: "number" as const },
  { key: "bottleNumber", label: "Bottle Number", type: "number" as const },
  { key: "purchaseDate", label: "Purchase Date" },
  { key: "purchasePrice", label: "Purchase Price", type: "number" as const },
  { key: "storageTemp", label: "Storage Temp", type: "number" as const },
  { key: "location", label: "Location" },
  { key: "notes", label: "Notes" },
];

const numOrUndef = (v: unknown): number | undefined =>
  v === undefined || v === null || v === "" ? undefined : Number(v);
const numOrNull = (v: unknown): number | null => numOrUndef(v) ?? null;
const strOrNull = (v: unknown): string | null =>
  typeof v === "string" && v !== "" ? v : null;

export default function BottlesPage() {
  const queryClient = useQueryClient();
  const [countryId, setCountryId] = useState<string>("");
  const [regionId, setRegionId] = useState<string>("");
  const [typeId, setTypeId] = useState<string>("");
  const [vintageYear, setVintageYear] = useState<string>("");
  const [favorites, setFavorites] = useState(false);
  const [searchTerm, setSearchTerm] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [pageNumber, setPageNumber] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  // Server-side sort state. The catalog `bottles` query has no sort args —
  // sorting lives on `userBottles` (cellar holdings), so requesting a sort
  // switches the listing to the cellar-scoped query. Only "quantity" is
  // sortable; bottle names are cross-schema and can't be sorted here.
  const [sort, setSort] = useState<{ key: string; desc: boolean } | null>(null);

  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedSearch(searchTerm);
      setPageNumber(1);
    }, 300);
    return () => clearTimeout(timer);
  }, [searchTerm]);

  useEffect(() => {
    const term = debouncedSearch.trim();
    if (!term) return;
    // Same rule as the pantry: only settled searches are recorded —
    // never prefixes mid-typing. See items/page.tsx.
    const timer = setTimeout(() => void api.recordSearch("bottle", term), 1500);
    return () => clearTimeout(timer);
  }, [debouncedSearch]);

  const [dialogOpen, setDialogOpen] = useState(false);
  const [dialogData, setDialogData] = useState<Record<string, unknown>>({});
  const [isCreate, setIsCreate] = useState(false);
  const [qtyBottle, setQtyBottle] = useState<Bottle | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Bottle | null>(null);
  // FK picker + add-to-cellar state (lives outside the generated fields).
  const [pickTypeId, setPickTypeId] = useState<number | "">("");
  const [pickCountryId, setPickCountryId] = useState<number | "">("");
  const [pickRegionId, setPickRegionId] = useState<number | "">("");
  const [pickVintageYear, setPickVintageYear] = useState<number | "">("");
  const [cellarBottle, setCellarBottle] = useState<Bottle | null>(null);
  const [cellarSearch, setCellarSearch] = useState("");
  // Member "submit new bottle" flow: the submit dialog plus a notice on
  // the cellar dialog while the fresh submission awaits admin review.
  const [submitOpen, setSubmitOpen] = useState(false);
  const [pendingNotice, setPendingNotice] = useState(false);
  const { me } = useMe();
  const isAdmin = me?.role === "admin";

  const countriesQuery = useQuery({
    queryKey: ["countries"],
    queryFn: () => api.getCountries(),
  });
  const regionsQuery = useQuery({
    queryKey: ["regions"],
    queryFn: () => api.getRegions(),
  });
  const typesQuery = useQuery({
    queryKey: ["types"],
    queryFn: () => api.getTypes(),
  });
  const vintagesQuery = useQuery({
    queryKey: ["vintages"],
    queryFn: () => api.getVintages(),
  });
  const cellarPickQuery = useQuery({
    queryKey: ["cellar-bottle-pick", cellarSearch],
    queryFn: () => api.searchBottles(cellarSearch),
    enabled: dialogOpen && isCreate && !isAdmin,
  });

  const listQuery = useQuery<PagedResult<Bottle>>({
    queryKey: [
      "bottles",
      countryId,
      regionId,
      typeId,
      vintageYear,
      favorites,
      debouncedSearch,
      pageNumber,
      pageSize,
      sort,
    ],
    queryFn: () =>
      sort
        ? // Sorted listings come from the cellar (userBottles) — the only
          // query with sort args. Catalog facet filters don't apply there.
          api.getUserBottlesPaged(pageNumber, pageSize, debouncedSearch, sort)
        : api.getBottlesPaged(pageNumber, pageSize, {
            search: debouncedSearch,
            countryId: countryId ? Number(countryId) : undefined,
            regionId: regionId ? Number(regionId) : undefined,
            typeId: typeId ? Number(typeId) : undefined,
            vintageYear: vintageYear ? Number(vintageYear) : undefined,
            favoritesOnly: favorites || undefined,
          }),
    placeholderData: (prev) => prev,
  });

  const countQuery = useQuery({
    queryKey: ["bottle-count"],
    queryFn: api.getBottleCount,
  });

  const invalidateBottles = () =>
    queryClient.invalidateQueries({ queryKey: ["bottles"] });

  const saveMutation = useMutation({
    mutationFn: async ({
      values,
      create,
    }: {
      values: Record<string, unknown>;
      create: boolean;
    }) => {
      const cellarInput = {
        quantity: numOrUndef(values.quantity),
        bottleNumber: numOrNull(values.bottleNumber),
        purchaseDate: strOrNull(values.purchaseDate),
        purchasePrice: numOrNull(values.purchasePrice),
        storageTemp: numOrNull(values.storageTemp),
        location: strOrNull(values.location),
        notes: strOrNull(values.notes),
      };
      const jobs: Promise<unknown>[] = [];

      let bottleID = create ? 0 : (values.bottleID as number);
      if (create && isAdmin) {
        const created = await api.createBottle(
          asEntity({
            ...values,
            typeID: pickTypeId === "" ? 0 : pickTypeId,
            countryID: pickCountryId === "" ? 0 : pickCountryId,
            regionID: pickRegionId === "" ? 0 : pickRegionId,
            vintageYear: pickVintageYear === "" ? 0 : pickVintageYear,
          })
        );
        bottleID = created.bottleID;
      } else if (create) {
        bottleID = cellarBottle?.bottleID ?? 0;
        if (!bottleID) throw new Error("Pick a bottle to add to the cellar");
      } else if (isAdmin) {
        jobs.push(
          api.updateBottle(bottleID, {
            ...asEntity(values),
            typeID: pickTypeId === "" ? undefined : pickTypeId,
            countryID: pickCountryId === "" ? undefined : pickCountryId,
            regionID: pickRegionId === "" ? undefined : pickRegionId,
            vintageYear: pickVintageYear === "" ? undefined : pickVintageYear,
          })
        );
      }

      jobs.push(api.updateUserBottle(bottleID, cellarInput));
      await Promise.all(jobs);
    },
    onSuccess: invalidateBottles,
  });

  const submitBottleMutation = useMutation({
    mutationFn: (values: Record<string, unknown>) => {
      if (
        pickTypeId === "" ||
        pickCountryId === "" ||
        pickRegionId === "" ||
        pickVintageYear === ""
      ) {
        return Promise.reject(
          new Error("Pick a type, country, region and vintage")
        );
      }
      return api.submitBottle(
        asEntity({
          ...values,
          typeID: pickTypeId,
          countryID: pickCountryId,
          regionID: pickRegionId,
          vintageYear: pickVintageYear,
        })
      );
    },
    // The pending bottle is immediately usable by its submitter: select it
    // in the cellar picker so the parent dialog can add it to the cellar.
    onSuccess: (b) => {
      setSubmitOpen(false);
      setCellarBottle(b);
      setPendingNotice(true);
      invalidateBottles();
      void queryClient.invalidateQueries({ queryKey: ["cellar-bottle-pick"] });
    },
  });

  const adjustQtyMutation = useMutation({
    mutationFn: ({ id, quantity }: { id: number; quantity: number }) =>
      api.adjustBottleQuantity(id, quantity),
    onSuccess: invalidateBottles,
  });

  const setFavoriteMutation = useMutation({
    mutationFn: ({ id, isFavorite }: { id: number; isFavorite: boolean }) =>
      api.setBottleFavorite(id, isFavorite),
    onSuccess: invalidateBottles,
  });

  const deleteMutation = useMutation({
    mutationFn: (row: Bottle) => api.deleteBottle(row.bottleID),
    onSuccess: invalidateBottles,
  });

  const handleCreate = () => {
    setIsCreate(true);
    setDialogData({});
    setPickTypeId("");
    setPickCountryId("");
    setPickRegionId("");
    setPickVintageYear("");
    setCellarBottle(null);
    setPendingNotice(false);
    setDialogOpen(true);
  };

  const handleEdit = (row: Bottle) => {
    void api.recordView("bottle", row.bottleID);
    setIsCreate(false);
    setPendingNotice(false);
    setDialogData({ ...row });
    setPickTypeId(row.typeID);
    setPickCountryId(row.countryID);
    setPickRegionId(row.regionID);
    setPickVintageYear(row.vintageYear);
    setDialogOpen(true);
  };

  const handleDelete = (row: Bottle) => {
    setDeleteTarget(row);
  };

  const handleSave = (values: Record<string, unknown>) => {
    saveMutation.mutate(
      { values, create: isCreate },
      { onSuccess: () => setDialogOpen(false) }
    );
  };

  // Only "quantity" is server-sortable — it maps to the cellar holding's
  // quantity column. Catalog attributes (vineyard/type/country/…) live in
  // the wine schema, which the cellar query can't join.
  const bottleTableFields: FieldDef<Bottle>[] = [
    { key: "vineyard", label: "Vineyard", sortable: false, render: (r) => r.vineyard ?? "—" },
    { key: "vintageYear", label: "Vintage", type: "number", sortable: false },
    { key: "type", label: "Type", sortable: false, render: (r) => r.type?.typeName ?? "—" },
    { key: "country", label: "Country", sortable: false, render: (r) => r.country?.countryName ?? "—" },
    { key: "region", label: "Region", sortable: false, render: (r) => r.region?.regionName ?? "—" },
    { key: "bottleSize", label: "Size", sortable: false },
    {
      key: "quantity",
      label: "Qty",
      sortable: true,
      render: (r) => (
        // Same stepper model as the pantry: +/-1 for the daily reality
        // ("drank one"), chip opens the dialog for exact counts.
        <Box sx={{ display: "inline-flex", alignItems: "center" }}>
          <IconButton
            size="small"
            aria-label={`Decrease ${r.vineyard ?? "bottle"} quantity`}
            disabled={r.quantity <= 0 || adjustQtyMutation.isPending}
            onClick={(e) => {
              e.stopPropagation();
              adjustQtyMutation.mutate({ id: r.bottleID, quantity: r.quantity - 1 });
            }}
          >
            <RemoveIcon fontSize="small" />
          </IconButton>
          <Chip
            size="small"
            variant="outlined"
            clickable
            label={r.quantity}
            onClick={() => setQtyBottle(r)}
            title="Set cellar quantity"
          />
          <IconButton
            size="small"
            aria-label={`Increase ${r.vineyard ?? "bottle"} quantity`}
            disabled={adjustQtyMutation.isPending}
            onClick={(e) => {
              e.stopPropagation();
              adjustQtyMutation.mutate({ id: r.bottleID, quantity: r.quantity + 1 });
            }}
          >
            <AddIcon fontSize="small" />
          </IconButton>
        </Box>
      ),
    },
    { key: "location", label: "Location", sortable: false, render: (r) => r.location ?? "—" },
    {
      key: "isFavorite",
      label: "Favorite",
      sortable: false,
      render: (r) => (
        <FavoriteToggle
          favorite={r.isFavorite}
          pending={setFavoriteMutation.isPending}
          onToggle={(fav) =>
            setFavoriteMutation.mutate({ id: r.bottleID, isFavorite: fav })
          }
        />
      ),
    },
  ];

  const countries = countriesQuery.data ?? [];
  const regions = regionsQuery.data ?? [];
  const types = typesQuery.data ?? [];
  const vintages = vintagesQuery.data ?? [];

  // Regions are filtered by the picked country when one is set.
  const pickRegions =
    pickCountryId === ""
      ? regions
      : regions.filter((r) => r.countryID === pickCountryId);

  // The toolbar's Region filter scopes to the selected Country the same
  // way — a region outside the country can never match a bottle anyway.
  const filterRegions =
    countryId === ""
      ? regions
      : regions.filter((r) => r.countryID === Number(countryId));

  // The type/country/region/vintage pickers — used by the admin create
  // dialog and by the member submit-new-bottle dialog.
  const bottlePickers = (
    <>
      <FormControl size="small" fullWidth sx={{ mt: 1 }}>
        <InputLabel id="bottle-type-label">Type</InputLabel>
        <Select
          labelId="bottle-type-label"
          label="Type"
          value={pickTypeId}
          onChange={(e) => setPickTypeId(Number(e.target.value))}
        >
          {types.map((t) => (
            <MenuItem key={t.typeID} value={t.typeID}>
              {t.typeName}
            </MenuItem>
          ))}
        </Select>
      </FormControl>
      <FormControl size="small" fullWidth sx={{ mt: 1 }}>
        <InputLabel id="bottle-country-label">Country</InputLabel>
        <Select
          labelId="bottle-country-label"
          label="Country"
          value={pickCountryId}
          onChange={(e) => {
            setPickCountryId(Number(e.target.value));
            setPickRegionId("");
          }}
        >
          {countries.map((c) => (
            <MenuItem key={c.countryID} value={c.countryID}>
              {c.countryName}
            </MenuItem>
          ))}
        </Select>
      </FormControl>
      <FormControl size="small" fullWidth sx={{ mt: 1 }}>
        <InputLabel id="bottle-region-label">Region</InputLabel>
        <Select
          labelId="bottle-region-label"
          label="Region"
          value={pickRegionId}
          onChange={(e) => setPickRegionId(Number(e.target.value))}
        >
          {pickRegions.map((r) => (
            <MenuItem key={r.regionID} value={r.regionID}>
              {r.regionName}
            </MenuItem>
          ))}
        </Select>
      </FormControl>
      <FormControl size="small" fullWidth sx={{ mt: 1 }}>
        <InputLabel id="bottle-vintage-label">Vintage</InputLabel>
        <Select
          labelId="bottle-vintage-label"
          label="Vintage"
          value={pickVintageYear}
          onChange={(e) => setPickVintageYear(Number(e.target.value))}
        >
          {vintages.map((v) => (
            <MenuItem key={v.vintageID} value={v.year}>
              {v.year}
            </MenuItem>
          ))}
        </Select>
      </FormControl>
    </>
  );

  const openSubmitDialog = () => {
    setPickTypeId("");
    setPickCountryId("");
    setPickRegionId("");
    setPickVintageYear("");
    setSubmitOpen(true);
  };

  const cellarPicker = isCreate && !isAdmin && (
    <>
      <Autocomplete
        options={cellarPickQuery.data ?? []}
        getOptionLabel={(b) =>
          `${b.vineyard ?? "Bottle"} ${b.vintageYear}${b.status === "pending" ? " (pending review)" : ""}`
        }
        isOptionEqualToValue={(a, b) => a.bottleID === b.bottleID}
        inputValue={cellarSearch}
        onInputChange={(_, v) => setCellarSearch(v)}
        value={cellarBottle}
        onChange={(_, v) => { setCellarBottle(v); setPendingNotice(false); }}
        loading={cellarPickQuery.isLoading}
        noOptionsText={
          <Box sx={{ display: "flex", alignItems: "center", gap: 1 }}>
            No catalog bottles found
            <Button size="small" onClick={openSubmitDialog}>
              Submit new bottle
            </Button>
          </Box>
        }
        renderInput={(params) => (
          <TextField {...params} label="Bottle" size="small" />
        )}
        sx={{ mt: 1 }}
      />
      {pendingNotice && (
        <Alert severity="info" sx={{ mt: 1 }}>
          Bottle submitted for review — it is visible to you now and you can
          add it to your cellar while an admin approves it.
        </Alert>
      )}
    </>
  );

  const pagedData = listQuery.data;
  const rows = pagedData?.items ?? [];

  return (
    <Box>
      <Box
        sx={{
          display: "flex",
          flexWrap: "wrap",
          gap: 2,
          alignItems: "center",
          mb: 2,
        }}
      >
        <FormControl sx={{ minWidth: 140 }}>
          <InputLabel id="filter-country-label">Country</InputLabel>
          <Select
            labelId="filter-country-label"
            value={countryId}
            onChange={(e) => {
              setCountryId(e.target.value);
              // A region picked under another country can never match —
              // clear it rather than leave a dead filter.
              setRegionId("");
              setPageNumber(1);
            }}
            label="Country"
          >
            <MenuItem value="">All</MenuItem>
            {countries.map((c) => (
              <MenuItem key={c.countryID} value={String(c.countryID)}>
                {c.countryName}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <FormControl sx={{ minWidth: 140 }}>
          <InputLabel id="filter-region-label">Region</InputLabel>
          <Select
            labelId="filter-region-label"
            value={regionId}
            onChange={(e) => { setRegionId(e.target.value); setPageNumber(1); }}
            label="Region"
          >
            <MenuItem value="">All</MenuItem>
            {filterRegions.map((r) => (
              <MenuItem key={r.regionID} value={String(r.regionID)}>
                {r.regionName}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <FormControl sx={{ minWidth: 140 }}>
          <InputLabel id="filter-type-label">Type</InputLabel>
          <Select
            labelId="filter-type-label"
            value={typeId}
            onChange={(e) => { setTypeId(e.target.value); setPageNumber(1); }}
            label="Type"
          >
            <MenuItem value="">All</MenuItem>
            {types.map((t) => (
              <MenuItem key={t.typeID} value={String(t.typeID)}>
                {t.typeName}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <FormControl sx={{ minWidth: 120 }}>
          <InputLabel id="filter-vintage-label">Vintage</InputLabel>
          <Select
            labelId="filter-vintage-label"
            value={vintageYear}
            onChange={(e) => { setVintageYear(e.target.value); setPageNumber(1); }}
            label="Vintage"
          >
            <MenuItem value="">All</MenuItem>
            {vintages.map((v) => (
              <MenuItem key={v.vintageID} value={String(v.year)}>
                {v.year}
              </MenuItem>
            ))}
          </Select>
        </FormControl>

        <FormControlLabel
          control={
            <Switch
              checked={favorites}
              onChange={(e) => { setFavorites(e.target.checked); setPageNumber(1); }}
            />
          }
          label="Favorites"
        />

        <TextField
          label="Search"
          value={searchTerm}
          onChange={(e) => setSearchTerm(e.target.value)}
        />

        {countQuery.data !== undefined && (
          <Typography variant="body1" sx={{ ml: "auto" }}>
            Total: {countQuery.data}
          </Typography>
        )}
      </Box>

      <DataTable
        title="Bottles"
        rows={rows}
        fields={bottleTableFields}
        isLoading={listQuery.isLoading}
        error={listQuery.error as Error | null}
        onCreate={handleCreate}
        onEdit={handleEdit}
        onDelete={isAdmin ? handleDelete : undefined}
        serverSort={(key, desc) => {
          setSort({ key, desc });
          setPageNumber(1);
        }}
        pagination={
          pagedData
            ? {
                pageNumber,
                pageSize,
                totalCount: pagedData.totalCount,
                totalPages: pagedData.totalPages,
                onPageChange: setPageNumber,
                onPageSizeChange: (size) => { setPageSize(size); setPageNumber(1); },
              }
            : undefined
        }
      />

      <CrudDialog
        open={dialogOpen}
        title={
          isCreate
            ? isAdmin
              ? "Create Bottle"
              : "Add Bottle to Cellar"
            : "Edit Bottle"
        }
        fields={isAdmin ? [...catalogFields, ...cellarFields] : cellarFields}
        values={dialogData}
        error={saveMutation.error as Error | null}
        extraFields={
          <>
            {cellarPicker}
            {isAdmin && bottlePickers}
          </>
        }
        onClose={() => setDialogOpen(false)}
        onSave={handleSave}
      />
      <CrudDialog
        open={submitOpen}
        title="Submit New Bottle"
        fields={catalogFields}
        values={{ vineyard: cellarSearch, bottleSize: "750ml" }}
        error={submitBottleMutation.error as Error | null}
        saving={submitBottleMutation.isPending}
        extraFields={
          <>
            <Alert severity="info" sx={{ mt: 1 }}>
              This bottle goes to an admin for review. You can add it to
              your cellar right away — other members see it once approved.
            </Alert>
            {bottlePickers}
          </>
        }
        onClose={() => setSubmitOpen(false)}
        onSave={(values) => submitBottleMutation.mutate(values)}
      />
      <QuantityDialog
        open={qtyBottle !== null}
        title={qtyBottle ? `Set ${qtyBottle.vineyard ?? "Bottle"} Quantity` : "Set Quantity"}
        label="Cellar quantity"
        confirmLabel="Save"
        min={0}
        initialValue={qtyBottle?.quantity}
        onClose={() => setQtyBottle(null)}
        onConfirm={(q) => {
          if (!qtyBottle) return;
          adjustQtyMutation.mutate({ id: qtyBottle.bottleID, quantity: q });
          setQtyBottle(null);
        }}
      />
      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete bottle"
        message={
          deleteTarget
            ? `Delete "${deleteTarget.vineyard ?? "this bottle"} ${deleteTarget.vintageYear}"? Its cellar record goes with it.`
            : ""
        }
        confirmLabel="Delete"
        destructive
        busy={deleteMutation.isPending}
        onConfirm={() => {
          const row = deleteTarget;
          setDeleteTarget(null);
          if (row) deleteMutation.mutate(row);
        }}
        onClose={() => setDeleteTarget(null)}
      />
    </Box>
  );
}
