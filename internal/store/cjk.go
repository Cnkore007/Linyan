package store

import (
	"strings"
	"unicode"
)

// IndexText transforms mixed CJK + ASCII text into space-separated tokens so
// SQLite FTS5 unicode61 accurately matches 1-2+ character Chinese phrases as well
// as normalized ASCII words without requiring external C++ tokenizer libraries.
func IndexText(s string) string {
	if s == "" {
		return ""
	}
	var out []string
	var asciiBuf strings.Builder
	var cjkRun []rune

	flushASCII := func() {
		if asciiBuf.Len() > 0 {
			out = append(out, strings.ToLower(asciiBuf.String()))
			asciiBuf.Reset()
		}
	}
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		for i, r := range cjkRun {
			out = append(out, string(r))
			if i+1 < len(cjkRun) {
				out = append(out, string(cjkRun[i:i+2]))
			}
		}
		cjkRun = cjkRun[:0]
	}

	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flushASCII()
			cjkRun = append(cjkRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			flushCJK()
			asciiBuf.WriteRune(unicode.ToLower(r))
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return strings.Join(out, " ")
}

// BuildFTSQuery converts a user query string into a safe FTS5 MATCH expression
// combining bigrams/tokens with OR for broad recall (ranking happens afterward).
func BuildFTSQuery(q string) string {
	raw := TokenizeSearchTerms(q)
	if len(raw) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, tok := range raw {
		if tok == "" {
			continue
		}
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		escaped := strings.ReplaceAll(tok, `"`, `""`)
		quoted = append(quoted, `"`+escaped+`"`)
	}
	return strings.Join(quoted, " OR ")
}

// TokenizeSearchTerms extracts normalized ASCII words and CJK bigrams (or single
// runes for 1-char CJK segments) for lexical ranking and FTS queries.
func TokenizeSearchTerms(s string) []string {
	var out []string
	var asciiBuf strings.Builder
	var cjkRun []rune

	flushASCII := func() {
		if asciiBuf.Len() > 0 {
			out = append(out, strings.ToLower(asciiBuf.String()))
			asciiBuf.Reset()
		}
	}
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		if len(cjkRun) == 1 {
			out = append(out, string(cjkRun[0]))
		} else {
			for i := 0; i+1 < len(cjkRun); i++ {
				out = append(out, string(cjkRun[i:i+2]))
			}
		}
		cjkRun = cjkRun[:0]
	}

	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flushASCII()
			cjkRun = append(cjkRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			flushCJK()
			asciiBuf.WriteRune(unicode.ToLower(r))
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return out
}
