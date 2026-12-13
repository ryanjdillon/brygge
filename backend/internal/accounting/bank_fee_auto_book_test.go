package accounting

import (
	"strings"
	"testing"
)

func TestValidateBankFeePattern(t *testing.T) {
	for p, ok := range map[string]bool{
		"^Transgebyr":            true,
		"(?i)gebyr":              true,
		"":                       false,
		"^(Transgebyr":           false,
		strings.Repeat("a", 200): true,
		strings.Repeat("a", 201): false,
		strings.Repeat("ø", 200): true,
	} {
		if err := ValidateBankFeePattern(p); (err == nil) != ok {
			t.Errorf("ValidateBankFeePattern(%q) = %v, want ok %v", p, err, ok)
		}
	}
}

func TestDecideBankFee(t *testing.T) {
	const capCents = 20000
	cases := []struct {
		name string
		row  bankFeeRow
		want string
	}{
		{"match", bankFeeRow{cents: -1250, periodStatus: "open"}, ""},
		{"at cap", bankFeeRow{cents: -capCents, periodStatus: "open"}, ""},
		{"over cap", bankFeeRow{cents: -capCents - 1, periodStatus: "open"}, reasonOverCap},
		{"declined first", bankFeeRow{cents: -capCents - 1, periodStatus: "", declined: true}, reasonDeclined},
		{"no period", bankFeeRow{cents: -300}, reasonNoPeriod},
		{"closed", bankFeeRow{cents: -300, periodStatus: "closed"}, reasonPeriodClosed},
		{"locked", bankFeeRow{cents: -300, periodStatus: "locked"}, reasonPeriodClosed},
	}
	for _, c := range cases {
		if got := decideBankFee(c.row, capCents); got != c.want {
			t.Errorf("%s: decideBankFee = %q, want %q", c.name, got, c.want)
		}
	}
}

// Tildel suggests 7700 Bankgebyrer for a bank fee row, not 7790 (BRY-764).
func TestDescriptionHintBankFee(t *testing.T) {
	accounts := map[string]suggestableAccount{
		"7700": {code: "7700", name: "Bankgebyrer", kind: "expense"},
		"7790": {code: "7790", name: "Andre driftskostnader", kind: "expense"},
	}
	got := descriptionHintSuggestions("Transgebyr Nettbank Bedrift", accounts)
	if len(got) != 1 || got[0].Code != BankFeeAccount {
		t.Errorf("hints = %+v, want only %s", got, BankFeeAccount)
	}
}
