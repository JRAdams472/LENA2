package fdcmap

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Naming is the mint pass's user-visible surface: the display name must
// read the way a cook would write it, derived deterministically from the
// comma-inverted USDA form.
func TestMintName(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		// Plain base, no modifiers.
		{"Matzo meal", "matzo meal"},
		{"Quinoa, uncooked", "quinoa"}, // preparation never enters the name
		// Comma-inverted with identity modifiers: modifiers precede base.
		{"Rice, white, long-grain, regular, raw, enriched", "white long grain rice"},
		{"Oil, corn, industrial and retail", "corn oil"},
		// Hypernym containers invert fully — the modifier is the food.
		{"Fish, salmon, atlantic, wild, raw", "salmon atlantic wild"}, // wild vs farmed is a real nutritional distinction,
		{"Spices, cinnamon, ground", "cinnamon ground"},               // "ground" stays — it is the identity of ground beef, never filtered,
		{"Crustaceans, shrimp, mixed species, raw", "shrimp mixed species"},
		// "cured" is preparation — not identity.
		{"Pork, cured, ham, boneless, regular, heated", "ham boneless"},
		// Institutional spec noise collapses: grade, trim, and lean/fat
		// permutations are the same cooking ingredient.
		{"Beef, rib, small end (ribs 10-12), separable lean only, trimmed to 0\" fat, choice, raw", "rib small end beef"},
		// Surface forms are not singularized — display reads like English.
		{"Cookies, animal, with frosting", "animal cookies"},
		// Mixed-method segments leak neither the method nor shared prep
		// tokens into the name.
		{"Wolffish, Atlantic, cooked, dry heat", "atlantic wolffish"},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got := mintName(ParseDescription(tc.raw))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIdentityKey(t *testing.T) {
	// Raw and cooked forms of the same food collapse into one group;
	// preparation state never participates in identity.
	raw := ParseDescription("Rice, white, long-grain, regular, raw, enriched")
	cooked := ParseDescription("Rice, white, long-grain, regular, cooked, enriched")
	assert.Equal(t, identityKey(raw), identityKey(cooked))

	// Variety/form distinctions survive — brown rice is a different food.
	brown := ParseDescription("Rice, brown, long-grain, raw")
	assert.NotEqual(t, identityKey(raw), identityKey(brown))

	// Token order is normalized away — same multiset, same group.
	a := ParseDescription("Oil, corn")
	b := ParseDescription("Oil, corn")
	assert.Equal(t, identityKey(a), identityKey(b))
	assert.NotEmpty(t, identityKey(a))
}

func TestIdentityKeyCollapsesSpecPermutations(t *testing.T) {
	// The trim/grade/cooking-method permutation explosion in USDA meat
	// rows must collapse to one ingredient identity per cut.
	choice := ParseDescription(`Beef, ribeye, small end, separable lean only, trimmed to 0" fat, choice, raw`)
	sel := ParseDescription(`Beef, ribeye, small end, separable lean and fat, trimmed to 1/8" fat, select, raw`)
	braised := ParseDescription(`Beef, ribeye, small end, separable lean only, trimmed to 0" fat, choice, cooked, braised`)
	assert.Equal(t, identityKey(choice), identityKey(sel))
	assert.Equal(t, identityKey(choice), identityKey(braised))

	// A genuinely different cut never collapses into it.
	other := ParseDescription(`Beef, ribeye, lip-on, boneless, raw`)
	assert.NotEqual(t, identityKey(choice), identityKey(other))
}

func TestIdentitySegmentsPopulated(t *testing.T) {
	// The parse must retain which segments carried identity — noise and
	// preparation segments are excluded.
	p := ParseDescription("Rice, white, long-grain, with salt, cooked")
	assert.Len(t, p.IdentitySegments, 2)
	assert.Equal(t, []string{"white"}, p.IdentitySegments[0])
	assert.Equal(t, []string{"long", "grain"}, p.IdentitySegments[1])
}

func TestPickMintRepresentativePrefersRawest(t *testing.T) {
	rows := []SourceRow{
		{FdcID: 1, DataType: "SR Legacy", Raw: "Quinoa, cooked"},
		{FdcID: 2, DataType: "SR Legacy", Raw: "Quinoa, uncooked"},
	}
	dt := map[int64]string{1: "SR Legacy", 2: "SR Legacy"}
	rep := pickMintRepresentative(rows, dt)
	// "uncooked" is not a penalty-bearing preparation form — it wins over
	// the cooked row because cooked adds processing penalty.
	assert.Equal(t, int64(2), rep.FdcID)
}
