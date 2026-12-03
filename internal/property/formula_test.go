package property

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// CanonicalFormula tests - the normal form is internal/arbitrary; what matters
// is that semantically-identical inputs collapse to the SAME string and that
// unparseable inputs report ok=false.
func TestCanonicalFormula(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		// Atoms render verbatim, no wrapping.
		{"notes_last_contacted", "notes_last_contacted", true},
		{"NOW", "NOW", true},
		{"86400000", "86400000", true},
		{"2.5", "2.5", true},

		// Number literals take one normal form (HubSpot re-renders them).
		{"86400000.0", "86400000", true},
		{"086400000", "86400000", true},
		{"0.50", "0.5", true},
		{".5", "0.5", true},
		{"0.0", "0", true},
		{"((NOW - notes_last_contacted) / 86400000.0)", "((NOW - notes_last_contacted) / 86400000)", true},

		// A single binary op gets wrapped.
		{"NOW - notes_last_contacted", "(NOW - notes_last_contacted)", true},

		// The real-world case: outer parens are added by HubSpot; both forms
		// must normalise identically.
		{"(NOW - notes_last_contacted) / 86400000", "((NOW - notes_last_contacted) / 86400000)", true},
		{"((NOW - notes_last_contacted) / 86400000)", "((NOW - notes_last_contacted) / 86400000)", true},

		// Whitespace is irrelevant.
		{"( NOW  -   notes_last_contacted )/86400000", "((NOW - notes_last_contacted) / 86400000)", true},
		{"NOW-notes_last_contacted", "(NOW - notes_last_contacted)", true},

		// Precedence: * binds tighter than +.
		{"2 + 3 * 4", "(2 + (3 * 4))", true},
		{"(2 + 3) * 4", "((2 + 3) * 4)", true},

		// Left-associativity for same-precedence chains.
		{"10 - 3 - 2", "((10 - 3) - 2)", true},
		{"100 / 5 / 2", "((100 / 5) / 2)", true},

		// Unary minus.
		{"-5 + notes_last_contacted", "(-5 + notes_last_contacted)", true},

		// Function calls and bracketed property references.
		{"abs(NOW - notes_last_contacted)", "abs((NOW - notes_last_contacted))", true},
		{"max([properties.num_a], [properties.num_b])", "max([properties.num_a], [properties.num_b])", true},
		{"time_between(now(), [properties.notes_last_contacted])", "time_between(now(), [properties.notes_last_contacted])", true},

		// Constructs the parser does not model -> ok=false (fall back to exact).
		{"a > b", "", false},
		{"if(a == b, 1, 0)", "", false},
		{`"a string"`, "", false},
		{"a && b", "", false},
		{"", "", false},       // empty -> nothing to parse
		{"1 +", "", false},    // dangling operator
		{"(1 + 2", "", false}, // unbalanced paren
		{"1 2", "", false},    // trailing token
		{"foo(1,", "", false}, // unterminated call
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := CanonicalFormula(tc.in)
			if ok != tc.ok {
				t.Fatalf("CanonicalFormula(%q) ok=%v, want %v (got=%q)", tc.in, ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Errorf("CanonicalFormula(%q)=%q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFormulasEquivalent(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{
			// The headline case: HubSpot wraps the whole expression in an extra
			// outer paren pair on read-back. Config and stored must be equal.
			name: "outer paren wrap",
			a:    "(NOW - notes_last_contacted) / 86400000",
			b:    "((NOW - notes_last_contacted) / 86400000)",
			want: true,
		},
		{name: "whitespace only", a: "NOW-notes_last_contacted", b: "NOW - notes_last_contacted", want: true},
		{name: "precedence parens", a: "2 + 3 * 4", b: "(2 + (3 * 4))", want: true},
		{name: "function arg wrap", a: "abs(NOW - x)", b: "abs((NOW - x))", want: true},
		{name: "exact equal", a: "[properties.a] + 1", b: "[properties.a] + 1", want: true},
		{
			// A sandbox portal stored the declared formula with
			// the literal re-rendered.
			name: "number literal re-rendered",
			a:    "((NOW - notes_last_contacted) / 86400000)",
			b:    "((NOW - notes_last_contacted) / 86400000.0)",
			want: true,
		},
		{name: "different numbers", a: "x / 86400000", b: "x / 8640000.0", want: false},
		{name: "fraction matters", a: "x * 0.5", b: "x * 0.05", want: false},

		// Genuinely different computations must NOT be suppressed.
		{name: "different operand", a: "a - b", b: "a - c", want: false},
		{name: "different operator", a: "a + b", b: "a - b", want: false},
		{name: "grouping matters", a: "(2 + 3) * 4", b: "2 + 3 * 4", want: false},

		// Unparseable on one side: only exact-equal counts (conservative).
		{name: "unparseable but exact equal", a: "a > b ? 1 : 0", b: "a > b ? 1 : 0", want: true},
		{name: "unparseable not equal", a: "a > b", b: "a >= b", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formulasEquivalent(tc.a, tc.b); got != tc.want {
				t.Errorf("formulasEquivalent(%q,%q)=%v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// runFormulaPlanModifier drives the plan modifier with the given config/state/
// plan values and returns the resulting planned value.
func runFormulaPlanModifier(t *testing.T, config, state, plan types.String) types.String {
	t.Helper()
	req := planmodifier.StringRequest{
		ConfigValue: config,
		StateValue:  state,
		PlanValue:   plan,
	}
	resp := &planmodifier.StringResponse{PlanValue: plan}
	calcFormulaSemanticEquals{}.PlanModifyString(context.Background(), req, resp)
	return resp.PlanValue
}

func TestCalcFormulaSemanticEquals_PlanModifier(t *testing.T) {
	canonical := types.StringValue("((NOW - notes_last_contacted) / 86400000)")
	configForm := types.StringValue("(NOW - notes_last_contacted) / 86400000")

	t.Run("suppresses diff when semantically equal", func(t *testing.T) {
		// config (un-parenthesised) vs state (HubSpot canonical) -> plan should be
		// pinned back to the state value, erasing the diff.
		got := runFormulaPlanModifier(t, configForm, canonical, configForm)
		if got.ValueString() != canonical.ValueString() {
			t.Errorf("plan=%q, want it pinned to state %q", got.ValueString(), canonical.ValueString())
		}
	})

	t.Run("preserves genuine change", func(t *testing.T) {
		newFormula := types.StringValue("(NOW - hs_last_sales_activity_date) / 86400000")
		got := runFormulaPlanModifier(t, newFormula, canonical, newFormula)
		if got.ValueString() != newFormula.ValueString() {
			t.Errorf("plan=%q, want the new formula %q (not suppressed)", got.ValueString(), newFormula.ValueString())
		}
	})

	t.Run("no-op on create (null state)", func(t *testing.T) {
		got := runFormulaPlanModifier(t, configForm, types.StringNull(), configForm)
		if got.ValueString() != configForm.ValueString() {
			t.Errorf("plan=%q, want unchanged config %q on create", got.ValueString(), configForm.ValueString())
		}
	})

	t.Run("no-op on null config", func(t *testing.T) {
		// Non-calculated property: config is null, state may hold a stale value;
		// the modifier must not touch the plan.
		got := runFormulaPlanModifier(t, types.StringNull(), canonical, types.StringNull())
		if !got.IsNull() {
			t.Errorf("plan=%q, want null when config is null", got.ValueString())
		}
	})
}
