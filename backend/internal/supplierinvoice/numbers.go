package supplierinvoice

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// parseNOK reads a Norwegian number: spaces (also no-break and thin
// spaces) group thousands, a comma marks the decimals ("3 456,78"). When
// there is a comma, a dot also groups thousands ("3.456,78", as Tryg and
// Norengros print it). nil when it is not a number.
func parseNOK(s string) *float64 {
	if strings.Contains(s, ",") {
		s = strings.ReplaceAll(s, ".", "")
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', ' ', ' ', ' ':
			return -1
		case ',':
			return '.'
		}
		return r
	}, strings.TrimSpace(s))
	if s == "" || strings.Count(s, ".") > 1 {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// parseDateNO reads dd.mm.yyyy or dd.mm.yy (20yy). nil when it is not a
// date.
func parseDateNO(s string) *time.Time {
	s = strings.TrimSpace(s)
	layout := "02.01.2006"
	if len(s) == len("02.01.06") {
		layout = "02.01.06"
	}
	t, err := time.Parse(layout, s)
	if err != nil {
		return nil
	}
	return &t
}
