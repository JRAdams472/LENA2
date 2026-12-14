package fdcimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Options controls one import execution.
type Options struct {
	SourceType  string // branded | foundation | srlegacy
	ArchivePath string
	Operator    string
	ChunkSize   int  // rows per transaction; default 1000
	DryRun      bool // scan and detect, write nothing (measurement mode)
	ProgressFn  func(rowsScanned int64)
}

// Report is the machine-readable import outcome. It is persisted onto the
// batch row as JSONB and returned to the caller for the operator report.
type Report struct {
	BatchID         int64            `json:"batchId"`
	SourceType      string           `json:"sourceType"`
	ArchiveFile     string           `json:"archiveFile"`
	ArchiveSHA256   string           `json:"archiveSha256"`
	ArchiveBytes    int64            `json:"archiveBytes"`
	ArchiveVersion  string           `json:"archiveVersion"`
	Status          string           `json:"status"`
	Operator        string           `json:"operator"`
	DryRun          bool             `json:"dryRun"`
	Resumed         bool             `json:"resumed"`
	ResumedFromRow  int64            `json:"resumedFromRow"`
	AlreadyComplete bool             `json:"alreadyComplete"`
	RowsScanned     int64            `json:"rowsScanned"`
	RowsStaged      int64            `json:"rowsStaged"`
	RowsRejected    int64            `json:"rowsRejected"`
	RowsConflicted  int64            `json:"rowsConflicted"`
	NutrientRows    int64            `json:"nutrientRows"`
	PortionRows     int64            `json:"portionRows"`
	OverlapMatches  int64            `json:"overlapMatches"` // GTINs matching existing catalog rows — enrichment candidates, not conflicts
	ConflictsByType map[string]int64 `json:"conflictsByType"`
	StorageEstBytes int64            `json:"storageEstimateBytes"`
	Error           string           `json:"error,omitempty"`
	DurationMs      int64            `json:"durationMs"`
	StartedAt       string           `json:"startedAt"`
	CompletedAt     string           `json:"completedAt"`
}

// Importer runs archive imports against a database pool.
type Importer struct {
	pool *pgxpool.Pool
}

// New constructs an Importer.
func New(pool *pgxpool.Pool) *Importer {
	return &Importer{pool: pool}
}

// batchRow mirrors inventory.import_batch state needed for lifecycle decisions.
type batchRow struct {
	id             int64
	status         string
	resumeAfterRow int64
}

// stagedRow is one buffered source row awaiting its chunk transaction.
type stagedRow struct {
	idx       int64
	fdcID     int64
	gtinRaw   string
	gtin14    string
	row       BrandedFood
	generic   GenericFood
	conflicts []conflict
}

type conflict struct {
	typ    string
	detail map[string]any
}

type catalogHit struct {
	itemID int64
	name   string
}

var versionRe = regexp.MustCompile(`(\d{4}-\d{2}(?:-\d{2})?)`)

// Import runs the full import lifecycle: batch ensure/resume, streaming scan
// with conflict detection, chunked transactional staging, final report.
func (imp *Importer) Import(ctx context.Context, opts Options) (*Report, error) {
	start := time.Now()
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 1000
	}
	if opts.Operator == "" {
		opts.Operator = "unknown"
	}
	switch opts.SourceType {
	case "branded", "foundation", "srlegacy":
	default:
		return nil, fmt.Errorf("invalid source type %q", opts.SourceType)
	}

	info, err := InspectArchive(opts.ArchivePath)
	if err != nil {
		return nil, err
	}
	version := ""
	if m := versionRe.FindStringSubmatch(filepath.Base(opts.ArchivePath)); m != nil {
		version = m[1]
	}

	report := &Report{
		SourceType:      opts.SourceType,
		ArchiveFile:     info.JSONName,
		ArchiveSHA256:   info.SHA256,
		ArchiveBytes:    info.Bytes,
		ArchiveVersion:  version,
		Operator:        opts.Operator,
		DryRun:          opts.DryRun,
		ConflictsByType: map[string]int64{},
		StartedAt:       start.UTC().Format(time.RFC3339),
	}

	// --- Batch lifecycle: reuse-or-create keyed on exact archive identity ---
	var batch batchRow
	if !opts.DryRun {
		err = imp.pool.QueryRow(ctx,
			`SELECT batch_id, status, resume_after_row FROM inventory.import_batch
			 WHERE source_type = $1 AND archive_sha256 = $2`,
			opts.SourceType, info.SHA256).Scan(&batch.id, &batch.status, &batch.resumeAfterRow)
		if errors.Is(err, pgx.ErrNoRows) {
			err = imp.pool.QueryRow(ctx,
				`INSERT INTO inventory.import_batch
				   (source_type, archive_filename, archive_sha256, archive_bytes, archive_version, operator, chunk_size)
				 VALUES ($1, $2, $3, $4, $5, $6, $7)
				 RETURNING batch_id, status, resume_after_row`,
				opts.SourceType, filepath.Base(opts.ArchivePath), info.SHA256, info.Bytes,
				nilIfEmpty(version), opts.Operator, opts.ChunkSize).
				Scan(&batch.id, &batch.status, &batch.resumeAfterRow)
		}
		if err != nil {
			return nil, fmt.Errorf("ensure batch: %w", err)
		}
		report.BatchID = batch.id
		if batch.status == "completed" {
			// Idempotent re-run: the archive is already fully imported.
			report.AlreadyComplete = true
			report.Status = "completed"
			report.CompletedAt = time.Now().UTC().Format(time.RFC3339)
			return report, imp.loadBatchCounts(ctx, report)
		}
		if batch.resumeAfterRow > 0 {
			report.Resumed = true
			report.ResumedFromRow = batch.resumeAfterRow
			// Seed counters from what earlier partial runs already committed,
			// so the final report reflects the whole batch, not just the tail.
			srcTable := "item_source"
			if opts.SourceType != "branded" {
				srcTable = "ingredient_source"
			}
			_ = imp.pool.QueryRow(ctx,
				fmt.Sprintf(`SELECT
					(SELECT count(*) FROM inventory.%s WHERE batch_id = $1),
					(SELECT count(*) FROM inventory.import_conflict WHERE batch_id = $1)`, srcTable),
				batch.id).Scan(&report.RowsStaged, &report.RowsConflicted)
		}
	}

	// --- Existing-catalog UPC index for overlap/collision detection ---
	catalog, err := imp.loadCatalogUPCs(ctx)
	if err != nil {
		return nil, fmt.Errorf("load catalog upcs: %w", err)
	}

	// --- Streaming scan ---
	stream, err := OpenJSONStream(opts.ArchivePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()

	seen := map[string]bool{} // gtin14 values already seen this scan (dup detection)
	if report.Resumed && !opts.DryRun {
		// Pre-populate with GTINs already staged so resume dup detection stays correct.
		rows, qerr := imp.pool.Query(ctx,
			`SELECT gtin14 FROM inventory.item_source WHERE batch_id = $1 AND gtin14 IS NOT NULL`, batch.id)
		if qerr != nil {
			return nil, fmt.Errorf("load staged gtins: %w", qerr)
		}
		for rows.Next() {
			var g string
			if err := rows.Scan(&g); err == nil {
				seen[g] = true
			}
		}
		rows.Close()
	}

	var chunk []stagedRow
	flush := func() error {
		if len(chunk) == 0 {
			return nil
		}
		if !opts.DryRun {
			if err := imp.flushChunk(ctx, batch.id, opts.SourceType, chunk); err != nil {
				return err
			}
		}
		chunk = chunk[:0]
		return nil
	}

	scanErr := StreamRows(stream, func(rowIndex int64, raw json.RawMessage) error {
		report.RowsScanned++
		if opts.ProgressFn != nil && report.RowsScanned%20000 == 0 {
			opts.ProgressFn(report.RowsScanned)
		}
		if rowIndex <= batch.resumeAfterRow {
			return nil // already committed in a previous run
		}

		sr, rejected := imp.stageRow(opts.SourceType, rowIndex, raw, seen, catalog, report)
		if rejected {
			report.RowsRejected++
			report.RowsConflicted++
			if !opts.DryRun {
				chunk = append(chunk, sr) // conflicts-only row carries no source data but must flush its conflicts
			}
		} else {
			report.RowsStaged++
			if len(sr.conflicts) > 0 {
				report.RowsConflicted++
			}
			chunk = append(chunk, sr)
		}
		report.NutrientRows += int64(len(sr.row.FoodNutrients) + len(sr.generic.FoodNutrients))
		report.PortionRows += int64(len(sr.generic.FoodPortions))

		if len(chunk) >= opts.ChunkSize {
			return flush()
		}
		return nil
	})
	if scanErr != nil {
		// Failed chunks are reported, not swallowed: the operator gets the
		// partial report and the batch cursor marks exactly where to resume.
		imp.markFailed(ctx, batch.id, opts.DryRun)
		report.Status = "failed"
		report.DurationMs = time.Since(start).Milliseconds()
		report.Error = scanErr.Error()
		return report, scanErr
	}
	if err := flush(); err != nil {
		imp.markFailed(ctx, batch.id, opts.DryRun)
		report.Status = "failed"
		report.DurationMs = time.Since(start).Milliseconds()
		report.Error = err.Error()
		return report, fmt.Errorf("final flush: %w", err)
	}

	report.Status = "completed"
	report.DurationMs = time.Since(start).Milliseconds()
	report.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	// Storage estimate: measured constants from the P0 profile — a staged
	// source row ~1KiB, a nutrient row ~110 bytes, a portion row ~90 bytes,
	// plus indexes at roughly the same again. Deliberately conservative.
	report.StorageEstBytes = report.RowsStaged*1024*2 + report.NutrientRows*110*2 + report.PortionRows*90*2

	if !opts.DryRun {
		if err := imp.completeBatch(ctx, batch.id, report); err != nil {
			return nil, fmt.Errorf("complete batch: %w", err)
		}
	}
	return report, nil
}

// stageRow parses and validates one archive row. Rejected rows return
// rejected=true with conflicts populated but no usable source data.
func (imp *Importer) stageRow(sourceType string, rowIndex int64, raw json.RawMessage, seen map[string]bool, catalog *catalogIndex, report *Report) (stagedRow, bool) {
	sr := stagedRow{idx: rowIndex}
	addConflict := func(typ string, detail map[string]any) {
		sr.conflicts = append(sr.conflicts, conflict{typ: typ, detail: detail})
		report.ConflictsByType[typ]++
	}
	if sourceType == "branded" {
		var f BrandedFood
		if err := json.Unmarshal(raw, &f); err != nil {
			addConflict("malformed_row", map[string]any{"error": err.Error()})
			return sr, true
		}
		if f.FdcID == 0 {
			addConflict("malformed_row", map[string]any{"error": "missing fdcId"})
			return sr, true
		}
		sr.fdcID = f.FdcID
		sr.row = f
		sr.gtinRaw = strings.TrimSpace(f.GtinUpc)

		if sr.gtinRaw != "" {
			if g, ok := NormalizeGTIN(sr.gtinRaw); ok {
				sr.gtin14 = g
				if seen[g] {
					addConflict("gtin_duplicate", map[string]any{"gtin14": g})
				} else {
					seen[g] = true
				}
				if hit, found := catalog.byGTIN[g]; found {
					if nameSimilar(hit.name, f.Description) {
						report.OverlapMatches++
					} else {
						addConflict("upc_collision", map[string]any{
							"gtin14": g, "existingItemId": hit.itemID, "existingName": hit.name,
						})
					}
				}
			} else {
				addConflict("gtin_nonnumeric", map[string]any{"gtinRaw": sr.gtinRaw})
			}
		}
		if len(f.Description) > 200 {
			addConflict("overlong_field", map[string]any{"field": "description", "length": len(f.Description)})
		}
		if len(f.BrandOwner) > 200 {
			addConflict("overlong_field", map[string]any{"field": "brandOwner", "length": len(f.BrandOwner)})
		}
		// Prospective (name, brand) uniqueness signal: the FDC description
		// exactly matches an existing item's name but the barcodes differ —
		// activation cannot upsert both under one (name, brand) key. P1
		// approximation: brand matching is unresolved until Phase 3, so this
		// flags the name collision for review rather than adjudicating it.
		if hit, found := catalog.byName[strings.ToLower(strings.TrimSpace(f.Description))]; found {
			if sr.gtin14 == "" || catalog.byGTIN[sr.gtin14].itemID != hit.itemID {
				addConflict("name_brand_conflict", map[string]any{
					"existingItemId": hit.itemID, "existingName": hit.name,
					"note": "exact name match with different or missing barcode; activation must deduplicate",
				})
			}
		}
		return sr, false
	}

	// foundation / srlegacy
	var g GenericFood
	if err := json.Unmarshal(raw, &g); err != nil {
		addConflict("malformed_row", map[string]any{"error": err.Error()})
		return sr, true
	}
	if g.FdcID == 0 {
		addConflict("malformed_row", map[string]any{"error": "missing fdcId"})
		return sr, true
	}
	sr.fdcID = g.FdcID
	sr.generic = g
	if len(g.Description) > 200 {
		addConflict("overlong_field", map[string]any{"field": "description", "length": len(g.Description)})
	}
	return sr, false
}

// flushChunk writes one chunk in a single transaction. Every table is
// bulk-loaded with a single CopyFrom per chunk — per-row INSERTs cost
// roughly an order of magnitude more at archive scale (measured in the
// LEN-197 verification run).
//
// No ON CONFLICT is needed on the source-row copies: the batch cursor
// guarantees a row is never reprocessed, and a mid-chunk crash rolls the
// whole transaction back. A duplicate fdcId inside the archive itself fails
// loudly via the primary key — the correct treatment for source corruption.
func (imp *Importer) flushChunk(ctx context.Context, batchID int64, sourceType string, chunk []stagedRow) error {
	tx, err := imp.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var maxRow int64
	sourceRows := make([][]any, 0, len(chunk))
	nutrientRows := make([][]any, 0, len(chunk)*8)
	portionRows := make([][]any, 0, len(chunk))
	conflictRows := make([][]any, 0)

	for _, sr := range chunk {
		if sr.idx > maxRow {
			maxRow = sr.idx
		}
		for _, c := range sr.conflicts {
			detail, _ := json.Marshal(c.detail)
			conflictRows = append(conflictRows, []any{
				batchID, sr.idx, nilIfZeroI(sr.fdcID), nilIfEmpty(sr.gtinRaw), c.typ, detail,
			})
		}
		if sr.fdcID == 0 {
			continue // rejected row: conflict recorded, nothing to stage
		}

		if sourceType == "branded" {
			f := sr.row
			sourceRows = append(sourceRows, []any{
				batchID, sr.idx, f.FdcID, nilIfEmpty(sr.gtinRaw), nilIfEmpty(sr.gtin14),
				nilIfEmpty(f.Description), nilIfEmpty(f.BrandOwner), nilIfEmpty(f.BrandName),
				nilIfEmpty(f.SubbrandName), nilIfEmpty(f.BrandedFoodCategory),
				nilIfZero(f.ServingSize), nilIfEmpty(f.ServingSizeUnit), nilIfEmpty(f.HouseholdServingText),
				nilIfEmpty(f.Ingredients), nilIfEmpty(f.MarketCountry),
				parseDate(f.PublicationDate), parseDate(f.ModifiedDate), parseDate(f.AvailableDate),
				nilIfEmpty(f.DataSource),
			})
		} else {
			g := sr.generic
			dataType := "Foundation"
			if sourceType == "srlegacy" {
				dataType = "SR Legacy"
			}
			sourceRows = append(sourceRows, []any{
				batchID, sr.idx, g.FdcID, dataType, nilIfEmpty(g.Description),
				nilIfEmpty(g.FoodCategory.Description), nilIfEmpty(ndbString(g.NdbNumber)), parseDate(g.PublicationDate),
			})
		}

		// Nutrients: deduplicated within the row by USDA nutrient id (first
		// occurrence wins — repeats would violate the primary key and are a
		// source-data anomaly). Rows missing a nutrient id are kept under
		// synthetic negative keys so no data is silently dropped.
		nutrients := sr.row.FoodNutrients
		if sourceType != "branded" {
			nutrients = sr.generic.FoodNutrients
		}
		seenNutrient := map[int]bool{}
		nullSeq := 0
		for _, n := range nutrients {
			id := n.Nutrient.ID
			if id == 0 {
				nullSeq++
				id = -nullSeq
			} else if seenNutrient[id] {
				continue
			}
			seenNutrient[id] = true
			nutrientRows = append(nutrientRows, []any{
				batchID, sr.fdcID, id, nilIfEmpty(n.Nutrient.Number),
				nilIfEmpty(n.Nutrient.Name), nilIfEmpty(n.Nutrient.Unit), n.Amount,
			})
		}

		if sourceType != "branded" {
			for i, p := range sr.generic.FoodPortions {
				// SR Legacy puts the portion text in `modifier` and the
				// unit in measureUnit; Foundation prefers portionDescription.
				// "undetermined" is the archives' junk unit — store NULL.
				desc := p.PortionDescription
				if desc == "" {
					desc = p.Modifier
				}
				unit := p.MeasureUnit.Name
				if unit == "undetermined" {
					unit = ""
				}
				portionRows = append(portionRows, []any{
					batchID, sr.fdcID, i, nilIfZero(p.Amount), nilIfZero(p.GramWeight),
					nilIfEmpty(desc), nilIfEmpty(unit),
				})
			}
		}
	}

	copyIn := func(table string, cols []string, rows [][]any) error {
		if len(rows) == 0 {
			return nil
		}
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"inventory", table}, cols, pgx.CopyFromRows(rows))
		return err
	}

	if sourceType == "branded" {
		if err := copyIn("item_source",
			[]string{"batch_id", "row_index", "fdc_id", "gtin_raw", "gtin14", "description_raw", "brand_owner", "brand_name",
				"subbrand_name", "branded_category", "serving_size", "serving_size_unit", "household_serving_text",
				"ingredients_statement", "market_country", "publication_date", "modified_date", "available_date", "data_source"},
			sourceRows); err != nil {
			return fmt.Errorf("copy item_source: %w", err)
		}
	} else {
		if err := copyIn("ingredient_source",
			[]string{"batch_id", "row_index", "fdc_id", "data_type", "description_raw", "food_category", "ndb_number", "publication_date"},
			sourceRows); err != nil {
			return fmt.Errorf("copy ingredient_source: %w", err)
		}
	}
	if err := copyIn("source_nutrient",
		[]string{"batch_id", "fdc_id", "nutrient_fdc_id", "nutrient_number", "nutrient_name", "nutrient_unit", "amount"},
		nutrientRows); err != nil {
		return fmt.Errorf("copy nutrients: %w", err)
	}
	if err := copyIn("source_portion",
		[]string{"batch_id", "fdc_id", "seq", "amount", "gram_weight", "portion_description", "measure_unit"},
		portionRows); err != nil {
		return fmt.Errorf("copy portions: %w", err)
	}
	if err := copyIn("import_conflict",
		[]string{"batch_id", "row_index", "fdc_id", "gtin_raw", "conflict_type", "detail"},
		conflictRows); err != nil {
		return fmt.Errorf("copy conflicts: %w", err)
	}

	// Advance the resume cursor and counters atomically with the data.
	_, err = tx.Exec(ctx,
		`UPDATE inventory.import_batch
		 SET resume_after_row = GREATEST(resume_after_row, $2),
		     rows_scanned = rows_scanned + $3
		 WHERE batch_id = $1`,
		batchID, maxRow, int64(len(chunk)))
	if err != nil {
		return fmt.Errorf("advance cursor: %w", err)
	}
	return tx.Commit(ctx)
}

func (imp *Importer) completeBatch(ctx context.Context, batchID int64, report *Report) error {
	reportJSON, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = imp.pool.Exec(ctx,
		`UPDATE inventory.import_batch
		 SET status = 'completed', completed_at = now(), report = $2,
		     rows_scanned = $3, rows_staged = $4, rows_conflicted = $5, rows_rejected = $6
		 WHERE batch_id = $1`,
		batchID, reportJSON, report.RowsScanned, report.RowsStaged, report.RowsConflicted, report.RowsRejected)
	return err
}

func (imp *Importer) markFailed(ctx context.Context, batchID int64, dryRun bool) {
	if dryRun || batchID == 0 {
		return
	}
	_, _ = imp.pool.Exec(ctx,
		`UPDATE inventory.import_batch SET status = 'failed' WHERE batch_id = $1 AND status = 'running'`, batchID)
}

func (imp *Importer) loadBatchCounts(ctx context.Context, report *Report) error {
	return imp.pool.QueryRow(ctx,
		`SELECT rows_scanned, rows_staged, rows_conflicted, rows_rejected FROM inventory.import_batch WHERE batch_id = $1`,
		report.BatchID).Scan(&report.RowsScanned, &report.RowsStaged, &report.RowsConflicted, &report.RowsRejected)
}

// catalogIndex is the preloaded existing-catalog lookup: by normalized
// barcode for overlap/collision detection, by lowercased name for
// prospective (name, brand) uniqueness conflicts.
type catalogIndex struct {
	byGTIN map[string]catalogHit
	byName map[string]catalogHit
}

// loadCatalogUPCs builds the normalized-key lookup for every catalog row
// carrying a barcode. Keys normalize to GTIN-14 exactly as FDC values do,
// so unpadded legacy upc12 values match zero-padded FDC GTINs.
func (imp *Importer) loadCatalogUPCs(ctx context.Context) (*catalogIndex, error) {
	rows, err := imp.pool.Query(ctx,
		`SELECT item_id, name, upc12, upc14 FROM inventory.item`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	idx := &catalogIndex{byGTIN: map[string]catalogHit{}, byName: map[string]catalogHit{}}
	for rows.Next() {
		var id int64
		var name string
		var u12, u14 *string
		if err := rows.Scan(&id, &name, &u12, &u14); err != nil {
			return nil, err
		}
		hit := catalogHit{itemID: id, name: name}
		if _, exists := idx.byName[strings.ToLower(strings.TrimSpace(name))]; !exists {
			idx.byName[strings.ToLower(strings.TrimSpace(name))] = hit
		}
		for _, u := range []*string{u12, u14} {
			if u == nil {
				continue
			}
			if g, ok := NormalizeGTIN(*u); ok {
				if _, exists := idx.byGTIN[g]; !exists {
					idx.byGTIN[g] = hit
				}
			} else if stripped := stripLeadingZeros(*u); stripped != "" {
				// Non-standard legacy value — pad what we can.
				if g, ok := NormalizeGTIN(stripped); ok {
					if _, exists := idx.byGTIN[g]; !exists {
						idx.byGTIN[g] = hit
					}
				}
			}
		}
	}
	return idx, rows.Err()
}

// nameSimilar is a deliberately cheap heuristic for the upc_collision /
// overlap distinction: sharing any token of four or more characters counts
// as the same product. Activation (Phase 3) makes the final call with the
// real matching infrastructure; this only shapes the P1 report.
func nameSimilar(existing, fdcDesc string) bool {
	a := strings.Fields(strings.ToLower(existing))
	b := map[string]bool{}
	for _, t := range strings.Fields(strings.ToLower(fdcDesc)) {
		if len(t) >= 4 {
			b[t] = true
		}
	}
	for _, t := range a {
		if len(t) >= 4 && b[t] {
			return true
		}
	}
	return false
}

func nilIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nilIfZero(f float64) any {
	if f == 0 {
		return nil
	}
	return f
}

func nilIfZeroI(i int64) any {
	if i == 0 {
		return nil
	}
	return i
}

// ndbString normalizes ndbNumber, which arrives as a bare JSON number in
// real Foundation/SR Legacy archives but is documented as a string.
func ndbString(raw json.RawMessage) string {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return ""
	}
	return strings.Trim(t, `"`)
}

func parseDate(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, layout := range []string{"2006-01-02", "1/2/2006", "01/02/2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return nil
}
