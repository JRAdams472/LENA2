package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// writeSyntheticZip builds a small FDC-shaped archive in a temp dir.
func writeSyntheticZip(t *testing.T, jsonBody string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(jsonBody)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "synthetic.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProfileBrandedArchive(t *testing.T) {
	body := `{"BrandedFoods": [
{"foodClass":"Branded","description":"GRANOLA, RAISIN","fdcId":1106281,"dataType":"Branded","dataSource":"LI","gtinUpc":"01633636543505","brandOwner":"MICHELE'S","ingredients":"OATS, RAISINS","marketCountry":"United States","servingSize":28,"servingSizeUnit":"g","householdServingFullText":"0.25 cup","brandedFoodCategory":"Cereal","publicationDate":"11/13/2020","modifiedDate":"4/26/2020","foodNutrients":[{"nutrient":{"id":1003,"number":"203","name":"Protein","unitName":"g"},"amount":10.7},{"nutrient":{"id":1004,"number":"204","name":"Fat","unitName":"g"},"amount":25.0}],"foodUpdateLog":[{"fdcId":1106281,"publicationDate":"11/13/2020"}]},
{"foodClass":"Branded","description":"GRANOLA, RAISIN","fdcId":1106282,"dataType":"Branded","dataSource":"LI","gtinUpc":"01633636543506","brandOwner":"MICHELE'S","ingredients":"OATS, RAISINS","marketCountry":"United States","servingSize":30,"servingSizeUnit":"g","brandedFoodCategory":"Cereal","publicationDate":"1/2/2021","foodNutrients":[{"nutrient":{"id":1003,"number":"203","name":"Protein","unitName":"g"},"amount":11.0}]},
{"foodClass":"Branded","description":"RICE, BASMATI","fdcId":1106283,"dataType":"Branded","gtinUpc":"12345X","brandOwner":"","marketCountry":"Canada","servingSize":45,"servingSizeUnit":"GRM","brandedFoodCategory":"Rice","publicationDate":"5/5/2019","foodNutrients":[]}
]}`
	p, err := profileArchive(writeSyntheticZip(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if p.RowCount != 3 {
		t.Errorf("RowCount = %d, want 3", p.RowCount)
	}
	if p.RootKey != "BrandedFoods" {
		t.Errorf("RootKey = %q", p.RootKey)
	}
	if p.GtinUnique != 3 {
		t.Errorf("GtinUnique = %d, want 3", p.GtinUnique)
	}
	if p.GtinLeadingZero != 2 {
		t.Errorf("GtinLeadingZero = %d, want 2", p.GtinLeadingZero)
	}
	if p.GtinNonNumeric != 1 {
		t.Errorf("GtinNonNumeric = %d, want 1", p.GtinNonNumeric)
	}
	if p.GtinLengthHistogram["14"] != 2 {
		t.Errorf("len-14 gtins = %d, want 2", p.GtinLengthHistogram["14"])
	}
	if p.DupClusterCount != 1 || p.DupRowsInClusters != 2 {
		t.Errorf("dup clusters = %d rows %d, want 1/2", p.DupClusterCount, p.DupRowsInClusters)
	}
	if p.IngredientsPresent != 2 || p.IngredientsMissing != 1 {
		t.Errorf("ingredients present/missing = %d/%d", p.IngredientsPresent, p.IngredientsMissing)
	}
	if p.NutrientRowsTotal != 3 {
		t.Errorf("NutrientRowsTotal = %d, want 3", p.NutrientRowsTotal)
	}
	if p.NutrientDistinct != 2 {
		t.Errorf("NutrientDistinct = %d, want 2", p.NutrientDistinct)
	}
	if p.PublicationYears["2020"] != 1 || p.PublicationYears["2021"] != 1 {
		t.Errorf("publication years wrong: %v", p.PublicationYears)
	}
	if p.UpdateLogPresent != 1 {
		t.Errorf("UpdateLogPresent = %d, want 1", p.UpdateLogPresent)
	}
	if md := renderMarkdown(p); len(md) < 100 {
		t.Errorf("markdown report too short")
	}
}

func TestProfileFoundationArchive(t *testing.T) {
	body := `{"FoundationFoods": [
{"foodClass":"FinalFood","description":"Hummus, commercial","fdcId":1,"dataType":"Foundation","foodCategory":{"id":1,"code":"","description":"Legumes"},"publicationDate":"4/1/2019","foodNutrients":[{"nutrient":{"id":1120,"number":"334","name":"Cryptoxanthin","unitName":"µg"},"amount":3.0}],"foodPortions":[{"amount":1,"gramWeight":15,"portionDescription":"tbsp"}]}
]}`
	p, err := profileArchive(writeSyntheticZip(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if p.RowCount != 1 {
		t.Errorf("RowCount = %d, want 1", p.RowCount)
	}
	if p.RowsWithPortions != 1 || p.PortionRowsTotal != 1 {
		t.Errorf("portions = %d/%d", p.RowsWithPortions, p.PortionRowsTotal)
	}
	if p.Categories["Legumes"] != 1 {
		t.Errorf("categories = %v", p.Categories)
	}
}

func TestStreamFoodsRejectsBadShape(t *testing.T) {
	path := writeSyntheticZip(t, `{"wrong": 42}`)
	if _, err := profileArchive(path); err == nil {
		t.Fatal("expected error for non-array root")
	}
}
