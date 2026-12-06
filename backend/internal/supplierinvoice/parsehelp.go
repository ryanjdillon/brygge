package supplierinvoice

import (
	"regexp"
	"strings"
	"time"
)

// Helpers the supplier parsers share. A parser keeps only what is special
// to its layout: the labels and the order of the columns.

// nokAmount matches a Norwegian amount with two decimals, for a regexp
// capture group: groups of digits split by a space, a no-break space, a thin
// space or a dot, then a comma and the decimals ("3 456,78", "3.456,78").
const nokAmount = `-?\d[\d \x{00a0}\x{202f}.]*,\d{2}`

// hasOrgNr reports whether text holds the organisation number org (nine
// digits), printed with or without spaces ("981 929 055", "985345899MVA").
// The number must not be part of a longer run of digits.
func hasOrgNr(text, org string) bool {
	var b strings.Builder
	b.WriteString(`(?:^|\D)`)
	for i, r := range org {
		if i > 0 {
			b.WriteString(`\s?`)
		}
		b.WriteRune(r)
	}
	b.WriteString(`(?:\D|$)`)
	return regexp.MustCompile(b.String()).MatchString(text)
}

// containsFold reports whether text holds sub, ignoring case.
func containsFold(text, sub string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(sub))
}

// group returns the first capture group of the first match, or "".
func group(re *regexp.Regexp, text string) string {
	if m := re.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// dateGroup reads the first capture group of the first match as a date.
func dateGroup(re *regexp.Regexp, text string) *time.Time {
	if s := group(re, text); s != "" {
		return parseDateNO(s)
	}
	return nil
}

// amountGroup reads the first capture group of the first match as a
// Norwegian amount.
func amountGroup(re *regexp.Regexp, text string) *float64 {
	if s := group(re, text); s != "" {
		return parseNOK(s)
	}
	return nil
}

// cleanKID returns the KID as digits, or "" when s is not a KID.
func cleanKID(s string) string {
	kid, err := NormalizeKID(s)
	if err != nil {
		return ""
	}
	return kid
}

// periodSpan is the earliest start and the latest end of the matches of
// re, which has two groups: the start and the end date. A range that ends
// before it starts is skipped. The ends are not changed, so use it for
// invoices whose period ends on the last day of the usage.
func periodSpan(re *regexp.Regexp, text string) (from, to *time.Time) {
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		a, b := parseDateNO(m[1]), parseDateNO(m[2])
		if a == nil || b == nil || b.Before(*a) {
			continue
		}
		if from == nil || a.Before(*from) {
			from = a
		}
		if to == nil || b.After(*to) {
			to = b
		}
	}
	return from, to
}

// tableRow finds a header line that header matches and returns its columns
// and the columns of the line under it. ok is false when there is no such
// pair, or the two lines have a different number of columns.
func tableRow(text string, header *regexp.Regexp) (head, vals []string, ok bool) {
	lines := strings.Split(text, "\n")
	for i := 0; i+1 < len(lines); i++ {
		if !header.MatchString(lines[i]) {
			continue
		}
		head, vals = columns(lines[i]), columns(lines[i+1])
		if len(head) == len(vals) {
			return head, vals, true
		}
	}
	return nil, nil, false
}
