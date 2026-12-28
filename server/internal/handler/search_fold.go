package handler

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// foldSQL removes diacritics (đ included); naming the dictionary skips a lookup per row.
func foldSQL(expr string) string {
	return "unaccent('unaccent'::regdictionary, " + expr + ")"
}

// foldParam folds a query parameter once per statement instead of once per row.
func foldParam(expr string) string {
	return "(SELECT " + foldSQL(expr) + ")"
}

// escapeFolded escapes what unaccent later turns into a LIKE wildcard or escape.
var escapeFolded = strings.NewReplacer("％", `\％`, "﹪", `\﹪`, "＿", `\＿`, "＼", `\＼`, "﹨", `\﹨`, "∖", `\∖`)

// foldText is the rune-for-rune Go twin of foldSQL(LOWER(x)), for snippet positions.
func foldText(s string) string {
	return strings.Map(func(r rune) rune {
		r = unicode.ToLower(r)
		switch r {
		case 'đ':
			return 'd'
		case 'ø':
			return 'o'
		case 'ł':
			return 'l'
		}
		parts := []rune(norm.NFD.String(string(r)))
		if slices.ContainsFunc(parts[1:], func(p rune) bool { return !unicode.Is(unicode.Mn, p) }) {
			return r
		}
		return parts[0]
	}, s)
}
