package fdcimport

import "strings"

// NormalizeGTIN implements decision D1 of docs/catalog-import-policy.md:
// the canonical barcode key is the zero-padded 14-digit GTIN. The raw
// source value is never altered — it is stored verbatim alongside.
//
// Returns the padded key plus whether the raw value was usable at all.
// Unusable means: empty, contains non-digits, or longer than 14 digits.
// Shorter numeric values (UPC-E 8, UPC-A 12, EAN-13) pad cleanly; the
// all-zero sentinel and other real-world junk still normalize — the policy
// keeps rows, classification is a later concern.
func NormalizeGTIN(raw string) (gtin14 string, ok bool) {
	t := strings.TrimSpace(raw)
	if t == "" || len(t) > 14 {
		return "", false
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return strings.Repeat("0", 14-len(t)) + t, true
}

// stripLeadingZeros reverses padding for comparison against legacy catalog
// values that were stored unpadded.
func stripLeadingZeros(s string) string {
	return strings.TrimLeft(s, "0")
}
