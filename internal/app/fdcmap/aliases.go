package fdcmap

import (
	"context"
	"fmt"
	"strings"
)

// Alias generation turns mapped USDA rows into the phrasings users
// actually write on recipes and grocery lists. Two deterministic sources:
//
//  1. USDA canonical forms — comma-inverted descriptions rearranged into
//     natural order ("Milk, whole, 3.25% milkfat" → "whole milk"), both
//     modifier permutations for two-segment cases since English usage
//     varies ("long-grain white rice" and "white long-grain rice").
//  2. Number variants — singular/plural forms of the ingredient's own
//     name, because the catalog mixes both ("eggs" but "potato") and OCR
//     lines use whichever the recipe author wrote.
//
// Aliases are additive-only and never duplicate: the normalized unique
// index means first write wins, so generation order is deterministic
// (source rows in fdc_id order, curated variants after).

// neutralModVocab is the closed set of gradation tokens that never change
// WHICH food a row is — fat levels, flavor strength, fortification. Alias
// generation may tolerate these; anything else in the identity makes the
// row a different-enough food that aliasing it would be a false exact hit.
var neutralModVocab = map[string]bool{
	"whole": true, "lowfat": true, "nonfat": true, "reduced": true,
	"fat": true, "free": true, "low": true, "sodium": true,
	"sharp": true, "mild": true, "plain": true, "light": true,
	"organic": true, "enriched": true, "unenriched": true,
	"fortified": true, "calcium": true, "vitamin": true, "added": true,
	"extra": true, "virgin": true, "unsalted": true, "salted": true,
}

// sizeVocab is the closed set of USDA portion measures that are sizes
// rather than containers or volumes — the ones recipes use as adjectives.
var sizeVocab = map[string]bool{
	"small": true, "medium": true, "large": true,
	"extra large": true, "jumbo": true,
}

// aliasesForRow derives the natural-language alias candidates from one
// mapped row. Rows with heavy processing or product transformations are
// skipped — aliasing junk forms would degrade match precision.
func aliasesForRow(p ParsedDescription, ingName string) []string {
	if len(p.Base) == 0 {
		return nil
	}
	claimed := map[string]bool{}
	for _, t := range NormalizeTokens(ingName) {
		claimed[t] = true
	}
	// Row-level poison: species or derived-product tokens anywhere in the
	// identity make every alias from this row a potential false exact hit.
	// Digit segments (fat percentages) are dropped per-segment instead —
	// they ride along on the best canonical rows ("Milk, whole, 3.25%").
	for _, t := range p.IdentityTokens {
		if IsSpecies(t) || IsDerived(t) {
			return nil
		}
	}
	var mods []string
	seen := map[string]bool{}
	for _, seg := range p.Segments {
		if len(seg) == 0 {
			continue
		}
		allPrep := true
		for _, t := range seg {
			if !IsPrep(t) {
				allPrep = false
				break
			}
		}
		if allPrep {
			continue
		}
		// Keep only non-prep claimed-or-neutral tokens; a segment carrying
		// anything else (foreign qualifiers, digit noise) is dropped.
		var keep []string
		usable := true
		for _, t := range seg {
			switch {
			case claimed[t]:
				// part of the food's own name — contributes nothing new
			case neutralModVocab[t]:
				keep = append(keep, t)
			default:
				usable = false
			}
			if !usable {
				break
			}
		}
		if !usable {
			continue
		}
		// USDA says "without salt"; recipes say "unsalted".
		phrase := strings.Join(seg, " ")
		if phrase == "without salt" {
			keep = []string{"unsalted"}
		}
		key := strings.Join(keep, " ")
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		mods = append(mods, key)
		if len(mods) == 2 {
			break
		}
	}
	if len(mods) == 0 {
		return nil
	}
	// The base is the ingredient's own display name, not the USDA token
	// stream — catalog phrasing is the canonical form users write.
	return []string{strings.Join(append(append([]string{}, mods...), ingName), " ")}
}

// numberVariants derives singular/plural forms of the ingredient's own
// catalog name. Deterministic English approximation, documented as such:
// o/s/x/z/ch/sh take -es, consonant+y takes -ies, everything else -s;
// singularization reuses the match-key rules but rendered displayably.
func numberVariants(name string) []string {
	tokens := strings.Fields(name)
	if len(tokens) == 0 {
		return nil
	}
	last := tokens[len(tokens)-1]
	var variants []string
	if strings.HasSuffix(last, "s") && len(last) > 2 {
		// plural-looking: singularize the final token
		tokens[len(tokens)-1] = singularizeDisplay(last)
		variants = append(variants, strings.Join(tokens, " "))
	} else {
		// singular-looking: pluralize the final token
		tokens[len(tokens)-1] = pluralizeDisplay(last)
		v := strings.Join(tokens, " ")
		if v != name {
			variants = append(variants, v)
		}
	}
	return variants
}

func singularizeDisplay(tok string) string {
	lower := strings.ToLower(tok)
	switch {
	case strings.HasSuffix(lower, "ies") && len(lower) > 3:
		return tok[:len(tok)-3] + "y"
	case strings.HasSuffix(lower, "oes") && len(lower) > 3:
		return tok[:len(tok)-2]
	case strings.HasSuffix(lower, "ss") || strings.HasSuffix(lower, "us"):
		return tok
	case strings.HasSuffix(lower, "s"):
		return tok[:len(tok)-1]
	}
	return tok
}

func pluralizeDisplay(tok string) string {
	lower := strings.ToLower(tok)
	switch {
	case strings.HasSuffix(lower, "o") || strings.HasSuffix(lower, "s") ||
		strings.HasSuffix(lower, "x") || strings.HasSuffix(lower, "z") ||
		strings.HasSuffix(lower, "ch") || strings.HasSuffix(lower, "sh"):
		return tok + "es"
	case len(lower) > 1 && strings.HasSuffix(lower, "y") && !isVowel(lower[len(lower)-2]):
		return tok[:len(tok)-1] + "ies"
	}
	return tok + "s"
}

func isVowel(b byte) bool {
	return b == 'a' || b == 'e' || b == 'i' || b == 'o' || b == 'u'
}

// writeAliases persists alias candidates for one ingredient. FDC-sourced
// aliases are rewritten per run; curated/user rows are never touched.
// The normalized unique index makes duplicate insertion a skip, not an
// error — first writer owns the alias.
func (e *Engine) writeAliases(ctx context.Context, ingredientID int64, ingredientName string, rows []Decision, r *Report) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin aliases tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`DELETE FROM inventory.ingredient_alias WHERE ingredient_id = $1 AND source = 'fdc'`, ingredientID); err != nil {
		return fmt.Errorf("clear fdc aliases: %w", err)
	}

	type candidate struct {
		alias string
		fdcID *int64
	}
	var candidates []candidate
	seen := map[string]bool{}
	ingKey := strings.ToLower(ingredientName)
	for _, d := range rows {
		if d.State != "auto_mapped" && d.State != "reviewed" {
			continue
		}
		// Row-level poison checks live inside aliasesForRow: species or
		// derived tokens anywhere in the identity reject the whole row.
		for _, a := range aliasesForRow(d.parsed, ingredientName) {
			key := strings.ToLower(a)
			if key == ingKey || seen[key] {
				continue
			}
			seen[key] = true
			v := d.FdcID
			candidates = append(candidates, candidate{alias: a, fdcID: &v})
		}
	}
	// "Unsalted" is the canonical user phrasing but USDA encodes it as
	// "without salt" — a noise segment that never reaches canonical
	// parsing. Scan the raw descriptions directly; zero interaction with
	// the matching pipeline.
	unsalted := false
	for _, d := range rows {
		if strings.Contains(strings.ToLower(d.parsed.Raw), "without salt") {
			unsalted = true
			break
		}
	}
	if unsalted {
		for _, v := range append([]string{ingredientName}, numberVariants(ingredientName)...) {
			a := "unsalted " + v
			key := strings.ToLower(a)
			if key == ingKey || seen[key] {
				continue
			}
			seen[key] = true
			candidates = append(candidates, candidate{alias: a})
		}
	}

	// Number variants of the ingredient's own name — the highest-value
	// alias class for OCR matching, since recipes write either form freely.
	for _, v := range numberVariants(ingredientName) {
		key := strings.ToLower(v)
		if key == ingKey || seen[key] {
			continue
		}
		seen[key] = true
		candidates = append(candidates, candidate{alias: v})
	}

	// Size variants grounded in the ingredient's own portion table: when
	// USDA portions are sized ("large" egg), recipes write the size into
	// the line ("2 large eggs"). Data-driven, so only sizes that genuinely
	// exist for the food generate — no "large milk" noise.
	sizeRows, err := tx.Query(ctx, `
		SELECT DISTINCT lower(v) FROM (
			SELECT measure_unit AS v FROM inventory.ingredient_portion WHERE ingredient_id = $1
			UNION
			SELECT portion_description AS v FROM inventory.ingredient_portion WHERE ingredient_id = $1
		) vals WHERE v IS NOT NULL`, ingredientID)
	if err != nil {
		return fmt.Errorf("read portion sizes: %w", err)
	}
	var sizes []string
	for sizeRows.Next() {
		var s string
		if err := sizeRows.Scan(&s); err != nil {
			sizeRows.Close()
			return fmt.Errorf("scan portion size: %w", err)
		}
		if sizeVocab[s] {
			sizes = append(sizes, s)
		}
	}
	sizeRows.Close()
	for _, size := range sizes {
		for _, v := range append([]string{ingredientName}, numberVariants(ingredientName)...) {
			a := size + " " + v
			key := strings.ToLower(a)
			if key == ingKey || seen[key] {
				continue
			}
			seen[key] = true
			candidates = append(candidates, candidate{alias: a})
		}
	}

	for _, c := range candidates {
		tag, err := tx.Exec(ctx, `
			INSERT INTO inventory.ingredient_alias (ingredient_id, alias, source, fdc_id, created_by)
			VALUES ($1, $2, 'fdc', $3, $4)
			ON CONFLICT DO NOTHING`, ingredientID, c.alias, c.fdcID, e.by)
		if err != nil {
			return fmt.Errorf("insert alias %q: %w", c.alias, err)
		}
		if tag.RowsAffected() > 0 {
			r.AliasesWritten++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit aliases: %w", err)
	}
	return nil
}
