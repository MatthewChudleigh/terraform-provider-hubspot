package property

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
)

// HubSpot canonicalises a calculation_equation formula server-side: it parses
// the expression and re-renders it fully parenthesised with single spaces
// around every operator. Observed against the live 2026-03 API (a property's
// stored calculationFormula on read-back, not the create echo):
//
//	"(NOW - notes_last_contacted) / 86400000" -> "((NOW - notes_last_contacted) / 86400000)"
//	"( NOW  -  notes_last_contacted )/86400000" -> "((NOW - notes_last_contacted) / 86400000)"
//	"2 + 3 * 4"                                -> "(2 + (3 * 4))"   (precedence sub-grouping)
//	"(2 + 3) * 4"                              -> "((2 + 3) * 4)"   (parens are semantic)
//	"abs(NOW - notes_last_contacted)"          -> "abs((NOW - notes_last_contacted))"
//	"-5 + notes_last_contacted"                -> "(-5 + notes_last_contacted)"
//
// It can also re-render a number literal. Observed on a sandbox
// portal:
//
//	"((NOW - notes_last_contacted) / 86400000)" -> "((NOW - notes_last_contacted) / 86400000.0)"
//
// So a config formula that is *semantically* identical but textually different
// (outer parens, whitespace, redundant grouping) perpetually diffs against the
// stored form unless we compare them semantically.
//
// CanonicalFormula parses a formula and re-renders it into ONE normal form:
// every binary operation fully parenthesised, single-spaced operators, number
// literals in canonicalNumber form, other literals verbatim. The output is NOT
// meant to reproduce HubSpot's exact
// string - only to be deterministic, so that two semantically-identical
// formulas (e.g. the user's config and HubSpot's canonical form) collapse to
// the same string. Correct precedence, associativity, and paren handling is all
// that is required for that.
//
// It returns ok=false for any formula using a construct this parser does not
// model - comparison/boolean operators (>, <, ==, &&), string literals,
// conditionals (if/then), or any unexpected character. Callers MUST then fall
// back to exact string comparison; we never claim equivalence we cannot prove.
//
// Grammar (standard arithmetic precedence, left-associative):
//
//	expr    := term (('+' | '-') term)*
//	term    := factor (('*' | '/') factor)*
//	factor  := ('+' | '-') factor | primary
//	primary := number | bracket | ident ['(' [expr (',' expr)*] ')'] | '(' expr ')'
//
// `bracket` is HubSpot's [properties.foo] reference form, consumed opaquely so
// the bracketed/function style (e.g. max([properties.a], [properties.b]))
// normalises too, not just bare property names.
// It is exported so that tools which compare formulas outside a plan (for
// example a diff of two portals) can use the same normalisation. A raw string
// compare reads every formula that HubSpot has re-parenthesised as a change.
func CanonicalFormula(s string) (string, bool) {
	toks, ok := tokenize(s)
	if !ok {
		return "", false
	}
	p := &formulaParser{toks: toks}
	out, ok := p.parseExpr()
	if !ok {
		return "", false
	}
	if p.peek().kind != tokEOF {
		// Trailing tokens the grammar didn't consume - bail rather than guess.
		return "", false
	}
	return out, true
}

// formulasEquivalent reports whether two calculation formulas compute the same
// value. Exact-equal short-circuits; otherwise both are canonicalised and
// compared. If either side fails to parse, we conservatively report not-equal
// (the exact check already ran), so an unrecognised DSL construct never yields
// a false "no diff".
func formulasEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	ca, oka := CanonicalFormula(a)
	cb, okb := CanonicalFormula(b)
	if !oka || !okb {
		return false
	}
	return ca == cb
}

// --- tokenizer -------------------------------------------------------------

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokNum
	tokIdent
	tokBracket // opaque [properties.foo]
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokLParen
	tokRParen
	tokComma
)

type token struct {
	kind tokenKind
	text string // for tokNum / tokIdent / tokBracket
}

func tokenize(s string) ([]token, bool) {
	var toks []token
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '+':
			toks = append(toks, token{kind: tokPlus})
			i++
		case c == '-':
			toks = append(toks, token{kind: tokMinus})
			i++
		case c == '*':
			toks = append(toks, token{kind: tokStar})
			i++
		case c == '/':
			toks = append(toks, token{kind: tokSlash})
			i++
		case c == '(':
			toks = append(toks, token{kind: tokLParen})
			i++
		case c == ')':
			toks = append(toks, token{kind: tokRParen})
			i++
		case c == ',':
			toks = append(toks, token{kind: tokComma})
			i++
		case c == '[':
			// Opaque bracket reference: consume through the matching ']'.
			rel := strings.IndexByte(s[i:], ']')
			if rel < 0 {
				return nil, false
			}
			toks = append(toks, token{kind: tokBracket, text: s[i : i+rel+1]})
			i += rel + 1
		case isDigit(c) || (c == '.' && i+1 < len(s) && isDigit(s[i+1])):
			start := i
			seenDot := false
			for i < len(s) && (isDigit(s[i]) || (s[i] == '.' && !seenDot)) {
				if s[i] == '.' {
					seenDot = true
				}
				i++
			}
			toks = append(toks, token{kind: tokNum, text: s[start:i]})
		case isIdentStart(c):
			start := i
			for i < len(s) && isIdentPart(s[i]) {
				i++
			}
			toks = append(toks, token{kind: tokIdent, text: s[start:i]})
		default:
			// Any character we don't model (>, <, =, &, |, ", etc.) - bail so the
			// caller falls back to exact comparison.
			return nil, false
		}
	}
	toks = append(toks, token{kind: tokEOF})
	return toks, true
}

func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isIdentStart(c byte) bool { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isIdentPart(c byte) bool  { return isIdentStart(c) || isDigit(c) }

// --- parser ----------------------------------------------------------------

type formulaParser struct {
	toks []token
	pos  int
}

func (p *formulaParser) peek() token { return p.toks[p.pos] }
func (p *formulaParser) next() token { t := p.toks[p.pos]; p.pos++; return t }

func opString(k tokenKind) string {
	switch k {
	case tokPlus:
		return "+"
	case tokMinus:
		return "-"
	case tokStar:
		return "*"
	case tokSlash:
		return "/"
	default:
		return ""
	}
}

// expr := term (('+' | '-') term)*
func (p *formulaParser) parseExpr() (string, bool) {
	left, ok := p.parseTerm()
	if !ok {
		return "", false
	}
	for p.peek().kind == tokPlus || p.peek().kind == tokMinus {
		op := p.next()
		right, ok := p.parseTerm()
		if !ok {
			return "", false
		}
		left = "(" + left + " " + opString(op.kind) + " " + right + ")"
	}
	return left, true
}

// term := factor (('*' | '/') factor)*
func (p *formulaParser) parseTerm() (string, bool) {
	left, ok := p.parseFactor()
	if !ok {
		return "", false
	}
	for p.peek().kind == tokStar || p.peek().kind == tokSlash {
		op := p.next()
		right, ok := p.parseFactor()
		if !ok {
			return "", false
		}
		left = "(" + left + " " + opString(op.kind) + " " + right + ")"
	}
	return left, true
}

// factor := ('+' | '-') factor | primary
func (p *formulaParser) parseFactor() (string, bool) {
	if k := p.peek().kind; k == tokPlus || k == tokMinus {
		op := p.next()
		operand, ok := p.parseFactor()
		if !ok {
			return "", false
		}
		return opString(op.kind) + operand, true
	}
	return p.parsePrimary()
}

// primary := number | bracket | ident ['(' args ')'] | '(' expr ')'
func (p *formulaParser) parsePrimary() (string, bool) {
	t := p.peek()
	switch t.kind {
	case tokNum:
		p.next()
		return canonicalNumber(t.text), true
	case tokBracket:
		p.next()
		return t.text, true
	case tokIdent:
		p.next()
		if p.peek().kind != tokLParen {
			return t.text, true
		}
		// Function call: ident '(' [expr (',' expr)*] ')'.
		p.next() // consume '('
		var args []string
		if p.peek().kind != tokRParen {
			for {
				a, ok := p.parseExpr()
				if !ok {
					return "", false
				}
				args = append(args, a)
				if p.peek().kind == tokComma {
					p.next()
					continue
				}
				break
			}
		}
		if p.peek().kind != tokRParen {
			return "", false
		}
		p.next() // consume ')'
		return t.text + "(" + strings.Join(args, ", ") + ")", true
	case tokLParen:
		p.next() // consume '('
		inner, ok := p.parseExpr()
		if !ok {
			return "", false
		}
		if p.peek().kind != tokRParen {
			return "", false
		}
		p.next() // consume ')'
		// Drop the parentheses here: any binary node inside already added its
		// own, so this strips the redundant outer pair HubSpot canonicalises in.
		return inner, true
	default:
		return "", false
	}
}

// canonicalNumber renders a decimal literal in one normal form: no leading
// zeros on the integer part, no trailing zeros on the fraction, and no point
// when the fraction is empty. So "86400000.0", "086400000" and "86400000" are
// one number, and ".5" and "0.50" are "0.5".
//
// HubSpot re-renders literals this way itself. A sandbox portal
// stored the declared "86400000" as "86400000.0", so HubSpot treats
// them as the same value. The tokenizer only emits digits with at most one
// point, so the text needs no other check.
func canonicalNumber(s string) string {
	intPart, frac, _ := strings.Cut(s, ".")
	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	frac = strings.TrimRight(frac, "0")
	if frac == "" {
		return intPart
	}
	return intPart + "." + frac
}

// --- plan modifier ---------------------------------------------------------

// calcFormulaSemanticEquals suppresses the perpetual diff that arises because
// HubSpot canonicalises calculation_equation formulas server-side. When the
// configured formula and the prior state's formula are semantically identical,
// it pins the planned value to the prior state value so no update is planned.
//
// It is intentionally one-directional and conservative: it only acts when there
// is a prior state value and a known config value, and only when the two are
// provably equivalent. A genuine formula change (different computation) is never
// suppressed, and an unparseable formula falls back to exact comparison.
type calcFormulaSemanticEquals struct{}

func (calcFormulaSemanticEquals) Description(_ context.Context) string {
	return "Suppresses diffs between calculation formulas that are semantically identical after HubSpot's server-side canonicalisation (e.g. added outer parentheses, normalised whitespace)."
}

func (m calcFormulaSemanticEquals) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m calcFormulaSemanticEquals) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	// No prior value to compare against (create), or values not yet known.
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if req.PlanValue.IsUnknown() {
		return
	}
	if formulasEquivalent(req.ConfigValue.ValueString(), req.StateValue.ValueString()) {
		// Keep the already-stored (canonical) value; this removes the diff.
		resp.PlanValue = req.StateValue
	}
}
