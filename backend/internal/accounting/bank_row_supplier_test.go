package accounting

import "testing"

func TestNormalizeBankAccount(t *testing.T) {
	cases := map[string]string{
		"1234.56.78903":                       "12345678903",
		" 1234 56 78903 ":                     "12345678903",
		"12345678903":                         "12345678903",
		"NO93 8601 1117 947":                  "9386011117947",
		"12345":                               "",
		"":                                    "",
		"abc":                                 "",
		"1234567890123456789012345678901234":  "1234567890123456789012345678901234",
		"12345678901234567890123456789012345": "",
	}
	for in, want := range cases {
		if got := NormalizeBankAccount(in); got != want {
			t.Errorf("NormalizeBankAccount(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLinkSupplier(t *testing.T) {
	power := SupplierLink{ID: "p", Name: "Synthetic Power AS", AccountCode: "6300", BankAccounts: []string{"11112222333"}}
	phone := SupplierLink{ID: "t", Name: "Synthetic Phone AS", AccountCode: "6900", CounterpartMatch: "synthphone"}
	insurer := SupplierLink{
		ID: "i", Name: "Synthetic Insurance", BankAccounts: []string{"44445555666"}, CounterpartMatch: "Synthetic",
	}
	all := []SupplierLink{power, phone, insurer}

	cases := []struct {
		name                   string
		amount                 float64
		toAccount, counterpart string
		description            string
		suppliers              []SupplierLink
		want                   string
	}{
		{name: "account match, formatted", amount: -500, toAccount: "1111.22.22333", suppliers: all, want: "p"},
		{name: "account wins over a name match", amount: -500, toAccount: "11112222333", counterpart: "SYNTHPHONE NORGE", suppliers: all, want: "p"},
		{name: "name match is case-blind", amount: -500, counterpart: "SynthPhone Norge AS", suppliers: all, want: "t"},
		{name: "name match on description when no counterpart", amount: -500, description: "Nettgiro til SYNTHPHONE", suppliers: all, want: "t"},
		{name: "unknown account falls back to the name", amount: -500, toAccount: "99990000111", counterpart: "synthphone", suppliers: all, want: "t"},
		{name: "incoming row never links", amount: 500, toAccount: "11112222333", suppliers: all, want: ""},
		{name: "no match", amount: -500, toAccount: "99990000111", counterpart: "Someone Else", suppliers: all, want: ""},
		{name: "no suppliers", amount: -500, toAccount: "11112222333", want: ""},
		{name: "two name matches link neither", amount: -500, counterpart: "Synthetic SynthPhone", suppliers: all, want: ""},
		{
			name:   "two account matches link neither and do not fall through to the name",
			amount: -500, toAccount: "11112222333", counterpart: "synthphone",
			suppliers: []SupplierLink{power, {ID: "x", Name: "Copy", BankAccounts: []string{"11112222333"}}, phone},
			want:      "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := LinkSupplier(c.amount, c.toAccount, c.counterpart, c.description, c.suppliers)
			id := ""
			if got != nil {
				id = got.ID
			}
			if id != c.want {
				t.Fatalf("LinkSupplier = %q, want %q", id, c.want)
			}
		})
	}
}
