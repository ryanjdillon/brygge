package finance

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// nbsp keeps "3 000,00 kr" on one line: it groups thousands and
	// separates the amount from "kr".
	nbsp = "\u00a0"
	// minus is the true minus sign (U+2212), not a hyphen.
	minus = "\u2212"
)

// DefaultAccentColor is Brygge harbour teal (teal-600), the faktura accent of
// a club that has not chosen one.
const DefaultAccentColor = "#0e7c7b"

var accentColorRE = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// NormalizeAccentColor returns c as lower-case "#rrggbb" and true, or "" and
// false when c is not a six-digit hex colour. Surrounding space is trimmed.
func NormalizeAccentColor(c string) (string, bool) {
	c = strings.ToLower(strings.TrimSpace(c))
	if !accentColorRE.MatchString(c) {
		return "", false
	}
	return c, true
}

// formatNOK renders an amount the Norwegian way for the faktura PDF:
// 3000 → "3 000,00 kr" with no-break spaces, and a negative amount with a
// true minus ("−650,00 kr"). It rounds to whole øre first, so an amount that
// rounds to zero never prints as "−0,00 kr".
func formatNOK(amount float64) string {
	ore := int64(math.Round(amount * 100))
	sign := ""
	if ore < 0 {
		sign, ore = minus, -ore
	}
	digits := strconv.FormatInt(ore/100, 10)
	var b strings.Builder
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteString(nbsp)
		}
		b.WriteRune(r)
	}
	return sign + b.String() + "," + twoDigits(ore%100) + nbsp + "kr"
}

func twoDigits(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// formatDate is the Norwegian date, DD.MM.YYYY.
func formatDate(t time.Time) string { return t.Format("02.01.2006") }

// AddressLines is a member's postal address as the faktura prints it: the
// street line, then "postal code city". Empty parts are dropped, so a member
// with no address gets no lines (and never a stray ", ").
func AddressLines(street, postalCode, city string) []string {
	var lines []string
	if s := strings.TrimSpace(street); s != "" {
		lines = append(lines, s)
	}
	if pc := strings.TrimSpace(strings.TrimSpace(postalCode) + " " + strings.TrimSpace(city)); pc != "" {
		lines = append(lines, pc)
	}
	return lines
}

// SplitAddress turns a free-text address (the faktura form's recipient
// address) into lines: one per line of input, trimmed, empty lines dropped.
func SplitAddress(s string) []string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}
