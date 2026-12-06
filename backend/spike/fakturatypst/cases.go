package main

import (
	"time"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// cases are the BRY-738 sample renders. All names, addresses, numbers and
// amounts are made up.
func cases() []spikeCase {
	base := func() finance.Invoice {
		return finance.Invoice{
			ClubName:       "Eksempel Båtlag",
			OrgNumber:      "999 888 777",
			ClubAddress:    "Postboks 12, 5000 Bergen",
			Website:        "eksempelbatlag.example",
			TreasurerEmail: "kasserer@eksempelbatlag.example",
			MemberName:     "Kari Nordmann",
			InvoiceNumber:  1042,
			IssueDate:      time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			DueDate:        time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC),
			KID:            "000010420019",
			BankAccount:    "1234.56.78903",
		}
	}
	addr := []string{"Sjøveien 4", "5003 Bergen"}

	a := base()
	a.Lines = []finance.InvoiceLine{{Description: "Vintersesong 2026/2027, opplag på land", Quantity: 1, UnitPrice: 3000}}

	b := base()
	b.InvoiceNumber, b.KID = 1043, "000010430017"
	b.Lines = []finance.InvoiceLine{
		{Description: "Medlemskontingent 2027", Quantity: 1, UnitPrice: 650},
		{Description: "Båtplassleie 2027", SubDescription: "Plass B7, Snekke «Måken» 21 fot", Quantity: 1, UnitPrice: 4200},
		{Description: "Havneavgift", Quantity: 1, UnitPrice: 400},
		{Description: "Strømabonnement, fastledd", Quantity: 1, UnitPrice: 300},
		{Description: "Nøkkelbrikke, ekstra", Quantity: 2, UnitPrice: 150},
		{Description: "Dugnad ikke utført, frikjøp", SubDescription: "Vårdugnad 26.04.2026", Quantity: 1, UnitPrice: 500},
		{Description: "Vinteropplag, tilhengerplass", Quantity: 1, UnitPrice: 800},
		{Description: "Vaktordning, frikjøp", Quantity: 1, UnitPrice: 350},
	}

	c := base()
	c.InvoiceNumber, c.KID = 1044, "000010440015"
	c.Lines = []finance.InvoiceLine{
		{Description: "Strøm, forbruk til avlesning 24.04.2026: 412 kWh à 1,44 kr", SubDescription: "Måler 12, plass B7. Forrige avlesning 01.11.2025", Quantity: 1, UnitPrice: 593.28},
		{Description: "Strøm, forbruk til avlesning 30.06.2026: 268 kWh à 1,52 kr", SubDescription: "Måler 12, plass B7", Quantity: 1, UnitPrice: 407.36},
	}

	d := base()
	d.InvoiceNumber, d.CreditNote, d.CardRefund = 1051, true, true
	d.IssueDate = time.Date(2026, 9, 14, 0, 0, 0, 0, time.UTC)
	d.Lines = []finance.InvoiceLine{{Description: "Vintersesong 2026/2027, opplag på land", SubDescription: "Kreditert: dobbel fakturering", Quantity: 1, UnitPrice: -3000}}

	e := base()
	e.Lines = a.Lines

	f := base()
	f.InvoiceNumber, f.KID = 1045, "000010450013"
	f.MemberName = "Anne-Marie Christophersen-Østensjø Haugland"
	f.Lines = []finance.InvoiceLine{{Description: "Båtplassleie 2027", SubDescription: "Plass C18, Seilbåt «Havørn» 32 fot", Quantity: 1, UnitPrice: 6400}}

	return []spikeCase{
		{name: "after-a-one-line", inv: a, addressLines: addr},
		{name: "after-b-eight-lines", inv: b, addressLines: addr},
		{name: "after-c-power", inv: c, addressLines: addr},
		{name: "after-d-credit-note", inv: d, addressLines: addr, credits: 1042},
		{name: "after-e-kid-note", inv: e, addressLines: addr, kidNote: true},
		{name: "after-f-long-name-address", inv: f, addressLines: []string{"c/o Fjordbris Eiendomsforvaltning AS", "Kong Christian Frederiks plass 117, leilighet H0304", "5006 Bergen"}, kidNote: true},
	}
}
