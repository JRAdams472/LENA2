// Package fdcimport implements the streaming importer for USDA FoodData
// Central archives (LEN-197 / catalog-enrichment megaplan Phase 1).
//
// The importer reads FDC JSON zips without materializing them, writes
// provenance-tagged rows into the inventory schema staging tables in
// chunked transactions, and is resumable, idempotent, and observable.
// Nothing it writes is user-facing: activation into the canonical catalog
// is Phase 3.
package fdcimport

import "encoding/json"

// FoodNutrient is the nutrient subrecord shared by Branded and generic
// (Foundation / SR Legacy) FDC rows.
type FoodNutrient struct {
	Amount   float64 `json:"amount"`
	Nutrient struct {
		ID     int    `json:"id"`
		Number string `json:"number"`
		Name   string `json:"name"`
		Unit   string `json:"unitName"`
	} `json:"nutrient"`
}

// FoodPortion is the portion subrecord on Foundation / SR Legacy rows.
// measureUnit is an object in these archives.
type FoodPortion struct {
	Amount             float64 `json:"amount"`
	GramWeight         float64 `json:"gramWeight"`
	PortionDescription string  `json:"portionDescription"`
	// SR Legacy carries the portion's size/count text in `modifier`
	// ("large", "medium") with measureUnit typically "undetermined" —
	// without reading it the size vocabulary never reaches the catalog.
	Modifier    string `json:"modifier"`
	MeasureUnit struct {
		Name string `json:"name"`
	} `json:"measureUnit"`
}

// BrandedFood is the subset of a branded-food JSON record the importer
// stages. Unknown fields are ignored; the archive is the fidelity source.
type BrandedFood struct {
	FdcID                int64          `json:"fdcId"`
	GtinUpc              string         `json:"gtinUpc"`
	Description          string         `json:"description"`
	BrandOwner           string         `json:"brandOwner"`
	BrandName            string         `json:"brandName"`
	SubbrandName         string         `json:"subbrandName"`
	BrandedFoodCategory  string         `json:"brandedFoodCategory"`
	ServingSize          float64        `json:"servingSize"`
	ServingSizeUnit      string         `json:"servingSizeUnit"`
	HouseholdServingText string         `json:"householdServingFullText"`
	Ingredients          string         `json:"ingredients"`
	MarketCountry        string         `json:"marketCountry"`
	PublicationDate      string         `json:"publicationDate"`
	ModifiedDate         string         `json:"modifiedDate"`
	AvailableDate        string         `json:"availableDate"`
	DataSource           string         `json:"dataSource"`
	FoodNutrients        []FoodNutrient `json:"foodNutrients"`
}

// GenericFood covers Foundation and SR Legacy records. The two shapes are
// close enough that one struct handles both; the caller supplies the type
// discrimination from CLI intent rather than trusting the row.
type GenericFood struct {
	FdcID        int64  `json:"fdcId"`
	DataType     string `json:"dataType"`
	Description  string `json:"description"`
	FoodCategory struct {
		Description string `json:"description"`
	} `json:"foodCategory"`
	// NdbNumber is a JSON number in Foundation/SR Legacy archives (a string
	// in some legacy documentation) — RawMessage sidesteps the ambiguity;
	// ndbString() normalizes at staging time.
	NdbNumber       json.RawMessage `json:"ndbNumber"`
	PublicationDate string          `json:"publicationDate"`
	FoodNutrients   []FoodNutrient  `json:"foodNutrients"`
	FoodPortions    []FoodPortion   `json:"foodPortions"`
}
