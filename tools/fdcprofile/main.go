// Command fdcprofile streams a FoodData Central JSON zip archive and
// produces a machine-readable (JSON) and human-readable (Markdown) data
// quality profile. It never materializes the archive in memory: foods are
// decoded one at a time from the zip stream.
//
// Usage:
//
//	go run ./tools/fdcprofile -archive <path.zip> [-out profile.json] [-md profile.md]
//
// The archive itself is operator-supplied and must never be committed.
package main

import (
	"archive/zip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

// brandedFood mirrors the FDC Branded Foods record shape. Only the fields
// the profiler measures are decoded; the large foodNutrients array is
// captured as raw elements so nutrient identity/unit statistics are cheap.
type brandedFood struct {
	FoodClass                string          `json:"foodClass"`
	Description              string          `json:"description"`
	FdcID                    int64           `json:"fdcId"`
	DataType                 string          `json:"dataType"`
	DataSource               string          `json:"dataSource"`
	GtinUpc                  string          `json:"gtinUpc"`
	BrandOwner               string          `json:"brandOwner"`
	BrandName                string          `json:"brandName"`
	SubbrandName             string          `json:"subbrandName"`
	Ingredients              string          `json:"ingredients"`
	MarketCountry            string          `json:"marketCountry"`
	ServingSize              float64         `json:"servingSize"`
	ServingSizeUnit          string          `json:"servingSizeUnit"`
	HouseholdServingFullText string          `json:"householdServingFullText"`
	BrandedFoodCategory      string          `json:"brandedFoodCategory"`
	PublicationDate          string          `json:"publicationDate"`
	ModifiedDate             string          `json:"modifiedDate"`
	AvailableDate            string          `json:"availableDate"`
	FoodNutrients            []foodNutrient  `json:"foodNutrients"`
	FoodUpdateLog            []foodUpdateLog `json:"foodUpdateLog"`
}

type foodNutrient struct {
	Nutrient struct {
		ID       int64  `json:"id"`
		Number   string `json:"number"`
		Name     string `json:"name"`
		UnitName string `json:"unitName"`
	} `json:"nutrient"`
	Amount *float64 `json:"amount"`
}

type foodUpdateLog struct {
	FdcID           int64  `json:"fdcId"`
	PublicationDate string `json:"publicationDate"`
}

// foundationFood mirrors the Foundation/SR Legacy record shape, which lacks
// the branded-commerce fields but carries foodPortions and the same nutrient
// structure.
type foundationFood struct {
	FoodClass       string         `json:"foodClass"`
	Description     string         `json:"description"`
	FdcID           int64          `json:"fdcId"`
	DataType        string         `json:"dataType"`
	FoodCategory    *foodCategory  `json:"foodCategory"`
	PublicationDate string         `json:"publicationDate"`
	FoodNutrients   []foodNutrient `json:"foodNutrients"`
	FoodPortions    []foodPortion  `json:"foodPortions"`
}

type foodCategory struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Description string `json:"description"`
}

type foodPortion struct {
	Amount      float64 `json:"amount"`
	GramWeight  float64 `json:"gramWeight"`
	PortionDesc string  `json:"portionDescription"`
	// MeasureUnit is an object in Foundation/SR Legacy archives; Foundation
	// rows in some releases use portionDescription instead. RawMessage keeps
	// decode failure out of the critical path — portions are counted, not
	// interpreted, at this stage.
	MeasureUnit json.RawMessage `json:"measureUnit"`
}

// profile is the machine-readable output. Count maps use string keys so the
// JSON shape stays simple; top-N trimming happens in the report layer.
type profile struct {
	ArchiveFile           string            `json:"archiveFile"`
	ArchiveBytes          int64             `json:"archiveBytes"`
	ProfiledAt            string            `json:"profiledAt"`
	DurationMs            int64             `json:"durationMs"`
	RootKey               string            `json:"rootKey"`
	RowCount              int               `json:"rowCount"`
	RowParseErrors        int               `json:"rowParseErrors"`
	GtinPresent           int               `json:"gtinPresent"`
	GtinMissing           int               `json:"gtinMissing"`
	GtinUnique            int               `json:"gtinUnique"`
	GtinLengthHistogram   map[string]int    `json:"gtinLengthHistogram"`
	GtinLeadingZero       int               `json:"gtinLeadingZero"`
	GtinNonNumeric        int               `json:"gtinNonNumeric"`
	GtinDuplicateRows     int               `json:"gtinDuplicateRows"`
	MarketCountries       map[string]int    `json:"marketCountries"`
	DataSources           map[string]int    `json:"dataSources"`
	ServingUnits          map[string]int    `json:"servingUnits"`
	Categories            map[string]int    `json:"categories"`
	BrandOwnerCount       int               `json:"brandOwnerDistinct"`
	TopBrandOwners        []kv              `json:"topBrandOwners"`
	IngredientsPresent    int               `json:"ingredientsPresent"`
	IngredientsMissing    int               `json:"ingredientsMissing"`
	HouseholdServingPresent int             `json:"householdServingPresent"`
	UpdateLogPresent      int               `json:"updateLogPresent"`
	PublicationYears      map[string]int    `json:"publicationYears"`
	ModifiedYears         map[string]int    `json:"modifiedYears"`
	DupClusterCount       int               `json:"dupClusterCount"`
	DupRowsInClusters     int               `json:"dupRowsInClusters"`
	LargestDupClusters    []dupCluster      `json:"largestDupClusters"`
	NutrientRowsTotal     int64             `json:"nutrientRowsTotal"`
	NutrientDistinct      int               `json:"nutrientDistinct"`
	NutrientUnits         map[string]int    `json:"nutrientUnits"`
	NutrientPerRowMin     int               `json:"nutrientPerRowMin"`
	NutrientPerRowMax     int               `json:"nutrientPerRowMax"`
	NutrientPerRowMean    float64           `json:"nutrientPerRowMean"`
	PortionRowsTotal      int64             `json:"portionRowsTotal"`
	RowsWithPortions      int               `json:"rowsWithPortions"`
	EstimatedNutrientBytes int64           `json:"estimatedNutrientTableBytes"`
}

type kv struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type dupCluster struct {
	Key  string `json:"key"`
	Rows int    `json:"rows"`
}

func main() {
	archive := flag.String("archive", "", "path to the FDC JSON zip archive")
	outJSON := flag.String("out", "", "write machine-readable profile JSON here (default stdout)")
	outMD := flag.String("md", "", "write human-readable Markdown report here")
	flag.Parse()
	if *archive == "" {
		fmt.Fprintln(os.Stderr, "error: -archive is required")
		os.Exit(2)
	}

	p, err := profileArchive(*archive)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal: %v\n", err)
		os.Exit(1)
	}
	if *outJSON == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(*outJSON, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write json: %v\n", err)
		os.Exit(1)
	}
	if *outMD != "" {
		if err := os.WriteFile(*outMD, []byte(renderMarkdown(p)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error: write md: %v\n", err)
			os.Exit(1)
		}
	}
}

func profileArchive(path string) (*profile, error) {
	start := time.Now()
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()
	if len(zr.File) != 1 {
		return nil, fmt.Errorf("expected exactly one file in archive, got %d", len(zr.File))
	}
	zf := zr.File[0]
	rc, err := zf.Open()
	if err != nil {
		return nil, fmt.Errorf("open archived json: %w", err)
	}
	defer rc.Close()

	p := &profile{
		ArchiveFile:         zf.Name,
		ArchiveBytes:        int64(zf.UncompressedSize64),
		ProfiledAt:          start.UTC().Format(time.RFC3339),
		GtinLengthHistogram: map[string]int{},
		MarketCountries:     map[string]int{},
		DataSources:         map[string]int{},
		ServingUnits:        map[string]int{},
		Categories:          map[string]int{},
		PublicationYears:    map[string]int{},
		ModifiedYears:       map[string]int{},
		NutrientUnits:       map[string]int{},
		NutrientPerRowMin:   -1,
	}

	gtins := map[string]int{}
	owners := map[string]int{}
	dupKeys := map[string]int{}
	nutrientIDs := map[int64]bool{}
	var dupRowCount int

	rootKey, err := streamFoods(rc, func(raw json.RawMessage) error {
		p.RowCount++
		var probe struct {
			DataType string `json:"dataType"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			return fmt.Errorf("row %d: %w", p.RowCount, err)
		}
		if probe.DataType == "Branded" {
			profileBranded(raw, p, gtins, owners, dupKeys, nutrientIDs)
		} else {
			profileGeneric(raw, p, nutrientIDs)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.RootKey = rootKey

	p.GtinUnique = len(gtins)
	for _, n := range gtins {
		if n > 1 {
			p.GtinDuplicateRows += n - 1
		}
	}
	p.BrandOwnerCount = len(owners)
	p.TopBrandOwners = topN(owners, 25)
	p.NutrientDistinct = len(nutrientIDs)
	clusters := []dupCluster{}
	for k, n := range dupKeys {
		if n > 1 {
			clusters = append(clusters, dupCluster{Key: k, Rows: n})
			p.DupClusterCount++
			dupRowCount += n
		}
	}
	sort.Slice(clusters, func(i, j int) bool { return clusters[i].Rows > clusters[j].Rows })
	if len(clusters) > 15 {
		clusters = clusters[:15]
	}
	p.LargestDupClusters = clusters
	p.DupRowsInClusters = dupRowCount
	if p.RowCount > 0 {
		p.NutrientPerRowMean = float64(p.NutrientRowsTotal) / float64(p.RowCount)
	}
	// Rough storage estimate for a normalized nutrient table: one row per
	// food-nutrient value at ~48 bytes data + ~64 bytes index overhead.
	p.EstimatedNutrientBytes = p.NutrientRowsTotal * 112
	p.DurationMs = time.Since(start).Milliseconds()
	return p, nil
}

// streamFoods reads the single-key root object and invokes fn for each array
// element as raw JSON, one at a time. It returns the root array key.
func streamFoods(r io.Reader, fn func(json.RawMessage) error) (string, error) {
	dec := json.NewDecoder(r)
	// Consume opening '{'.
	if _, err := dec.Token(); err != nil {
		return "", fmt.Errorf("read open token: %w", err)
	}
	tok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("read root key: %w", err)
	}
	key, ok := tok.(string)
	if !ok {
		return "", fmt.Errorf("expected root key string, got %v", tok)
	}
	// Consume '['.
	tok, err = dec.Token()
	if err != nil {
		return "", fmt.Errorf("read array open: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return "", fmt.Errorf("expected root array, got %v", tok)
	}
	var n int
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return key, fmt.Errorf("decode element: %w", err)
		}
		if err := fn(raw); err != nil {
			return key, err
		}
		n++
		if n%10000 == 0 {
			fmt.Fprintf(os.Stderr, "progress: %d rows\n", n)
		}
	}
	fmt.Fprintf(os.Stderr, "progress: stream complete at %d rows\n", n)
	return key, nil
}

func profileBranded(raw json.RawMessage, p *profile, gtins, owners, dupKeys map[string]int, nutrientIDs map[int64]bool) {
	var f brandedFood
	if err := json.Unmarshal(raw, &f); err != nil {
		p.RowParseErrors++
	}
	gtin := strings.TrimSpace(f.GtinUpc)
	if gtin == "" {
		p.GtinMissing++
	} else {
		p.GtinPresent++
		gtins[gtin]++
		p.GtinLengthHistogram[fmt.Sprint(len(gtin))]++
		if strings.HasPrefix(gtin, "0") {
			p.GtinLeadingZero++
		}
		for _, r := range gtin {
			if r < '0' || r > '9' {
				p.GtinNonNumeric++
				break
			}
		}
	}
	p.MarketCountries[empty(f.MarketCountry)]++
	p.DataSources[empty(f.DataSource)]++
	p.ServingUnits[empty(f.ServingSizeUnit)]++
	p.Categories[empty(f.BrandedFoodCategory)]++
	owner := strings.TrimSpace(f.BrandOwner)
	if owner != "" {
		owners[owner]++
	}
	if strings.TrimSpace(f.Ingredients) != "" {
		p.IngredientsPresent++
	} else {
		p.IngredientsMissing++
	}
	if strings.TrimSpace(f.HouseholdServingFullText) != "" {
		p.HouseholdServingPresent++
	}
	if len(f.FoodUpdateLog) > 0 {
		p.UpdateLogPresent++
	}
	if y := yearOf(f.PublicationDate); y != "" {
		p.PublicationYears[y]++
	}
	if y := yearOf(f.ModifiedDate); y != "" {
		p.ModifiedYears[y]++
	}
	dupKeys[normalizeKey(f.Description)+"|"+normalizeKey(f.BrandOwner)]++
	profileNutrients(f.FoodNutrients, p, nutrientIDs)
}

func profileGeneric(raw json.RawMessage, p *profile, nutrientIDs map[int64]bool) {
	var f foundationFood
	if err := json.Unmarshal(raw, &f); err != nil {
		p.RowParseErrors++
	}
	cat := ""
	if f.FoodCategory != nil {
		cat = f.FoodCategory.Description
	}
	p.Categories[empty(cat)]++
	if y := yearOf(f.PublicationDate); y != "" {
		p.PublicationYears[y]++
	}
	p.PortionRowsTotal += int64(len(f.FoodPortions))
	if len(f.FoodPortions) > 0 {
		p.RowsWithPortions++
	}
	profileNutrients(f.FoodNutrients, p, nutrientIDs)
}

func profileNutrients(ns []foodNutrient, p *profile, nutrientIDs map[int64]bool) {
	p.NutrientRowsTotal += int64(len(ns))
	if p.NutrientPerRowMin < 0 || len(ns) < p.NutrientPerRowMin {
		p.NutrientPerRowMin = len(ns)
	}
	if len(ns) > p.NutrientPerRowMax {
		p.NutrientPerRowMax = len(ns)
	}
	for _, n := range ns {
		nutrientIDs[n.Nutrient.ID] = true
		p.NutrientUnits[empty(n.Nutrient.UnitName)]++
	}
}

func normalizeKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

func empty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(missing)"
	}
	return s
}

// yearOf extracts the trailing four-digit year from FDC's M/D/YYYY dates.
func yearOf(s string) string {
	if len(s) < 4 {
		return ""
	}
	return s[len(s)-4:]
}

func topN(m map[string]int, n int) []kv {
	list := make([]kv, 0, len(m))
	for k, v := range m {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Count > list[j].Count })
	if len(list) > n {
		list = list[:n]
	}
	return list
}

func renderMarkdown(p *profile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# FDC archive profile — %s\n\n", p.ArchiveFile)
	fmt.Fprintf(&b, "- profiled at %s in %.1fs\n", p.ProfiledAt, float64(p.DurationMs)/1000)
	fmt.Fprintf(&b, "- uncompressed archive: %.2f GiB, root key `%s`\n", float64(p.ArchiveBytes)/(1<<30), p.RootKey)
	fmt.Fprintf(&b, "- rows: **%d**\n\n", p.RowCount)
	writeMap := func(title string, m map[string]int, limit int) {
		fmt.Fprintf(&b, "## %s\n\n", title)
		for _, e := range topN(m, limit) {
			fmt.Fprintf(&b, "- `%s`: %d\n", e.Key, e.Count)
		}
		b.WriteString("\n")
	}
	if p.RootKey != "FoundationFoods" && p.RootKey != "SRLegacyFoods" {
		fmt.Fprintf(&b, "## GTIN/UPC\n\n")
		fmt.Fprintf(&b, "- present: %d, missing: %d, unique: %d, duplicate rows beyond first: %d\n", p.GtinPresent, p.GtinMissing, p.GtinUnique, p.GtinDuplicateRows)
		fmt.Fprintf(&b, "- leading zero: %d, non-numeric: %d\n\n", p.GtinLeadingZero, p.GtinNonNumeric)
		writeMap("GTIN length distribution", p.GtinLengthHistogram, 10)
		writeMap("Market countries", p.MarketCountries, 10)
		writeMap("Data sources", p.DataSources, 10)
		writeMap("Serving size units", p.ServingUnits, 20)
		fmt.Fprintf(&b, "## Brands\n\n- distinct brand owners: %d\n\n", p.BrandOwnerCount)
		fmt.Fprintf(&b, "## Categories\n\n")
		for _, e := range topN(p.Categories, 25) {
			fmt.Fprintf(&b, "- `%s`: %d\n", e.Key, e.Count)
		}
		fmt.Fprintf(&b, "\n## Duplicates\n\n- normalized description+brandOwner clusters with >1 row: %d covering %d rows\n\n", p.DupClusterCount, p.DupRowsInClusters)
		for _, c := range p.LargestDupClusters {
			fmt.Fprintf(&b, "- %d rows: `%s`\n", c.Rows, c.Key)
		}
		b.WriteString("\n")
	} else {
		fmt.Fprintf(&b, "## Portions\n\n- rows with portions: %d, total portion rows: %d\n\n", p.RowsWithPortions, p.PortionRowsTotal)
		writeMap("Categories", p.Categories, 30)
	}
	fmt.Fprintf(&b, "## Nutrients\n\n")
	fmt.Fprintf(&b, "- total nutrient value rows: %d\n", p.NutrientRowsTotal)
	fmt.Fprintf(&b, "- distinct nutrients: %d\n", p.NutrientDistinct)
	fmt.Fprintf(&b, "- per-row min/max/mean: %d/%d/%.1f\n", p.NutrientPerRowMin, p.NutrientPerRowMax, p.NutrientPerRowMean)
	fmt.Fprintf(&b, "- estimated normalized-table footprint: %.0f MiB\n\n", float64(p.EstimatedNutrientBytes)/(1<<20))
	fmt.Fprintf(&b, "## Freshness\n\n")
	writeMap("Publication years", p.PublicationYears, 15)
	writeMap("Modified years", p.ModifiedYears, 15)
	fmt.Fprintf(&b, "- rows with update log entries: %d\n", p.UpdateLogPresent)
	return b.String()
}
