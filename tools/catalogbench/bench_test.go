package main

import (
	"strings"
	"testing"
)

func TestExpectationMet(t *testing.T) {
	cases := []struct {
		got, expect string
		want        bool
	}{
		{"accepted", "accepted", true},
		{"suggested", "accepted", false},
		{"accepted", "accepted|suggested", true},
		{"suggested", "accepted|suggested", true},
		{"unmatched", "accepted|suggested", false},
		{"accepted", " accepted | suggested ", true},
	}
	for _, c := range cases {
		if got := expectationMet(c.got, c.expect); got != c.want {
			t.Errorf("expectationMet(%q, %q) = %v, want %v", c.got, c.expect, got, c.want)
		}
	}
}

func TestPercentile(t *testing.T) {
	xs := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if p := percentile(xs, 0.5); p < 4 || p > 7 {
		t.Errorf("p50 of 1..10 = %v, want mid-range", p)
	}
	if p := percentile(xs, 0.95); p < 9 {
		t.Errorf("p95 of 1..10 = %v, want near max", p)
	}
	if p := percentile(nil, 0.95); p != 0 {
		t.Errorf("percentile of empty = %v, want 0", p)
	}
}

func TestRenderReport(t *testing.T) {
	r := &report{
		GeneratedAt: "2026-12-11T00:00:00Z",
		DurationMs:  1000,
		UPC:         upcMetrics{Total: 10, Hits: 5, HitRate: 0.5, CorrectRate: 0.8, BySlice: map[string]int{"x": 2}, SliceTotals: map[string]int{"x": 4}},
		Search:      searchMetrics{Cases: 3, MeanPrecision5: 0.4},
		OCR:         ocrMetrics{Cases: 5, Accepted: 2, Failures: []ocrFailure{{Line: "x", Expect: "accepted", Got: "unmatched"}}},
		Storage:     storageMetrics{TotalDatabaseBytes: 1 << 20, TableSizesBytes: map[string]int64{"inventory.item": 1 << 19}},
		NoiseProbes: []noiseProbeResult{{Query: "cheese", MatchCount: 100}},
	}
	md := renderReport(r)
	for _, want := range []string{"Catalog benchmark report", "UPC lookup", "Item search", "OCR/recipe matching", "Storage", "Noise probes", "inventory.item", "expectation failures"} {
		if !strings.Contains(md, want) {
			t.Errorf("report missing %q", want)
		}
	}
}
