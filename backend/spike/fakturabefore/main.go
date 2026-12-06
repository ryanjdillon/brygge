// Command fakturabefore renders the current fpdf faktura for synthetic case
// (a), as the "before" sample for the BRY-738 design spike. Spike code only:
// not wired into any production path.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/brygge-klubb/brygge/internal/finance"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fakturabefore OUT.pdf")
		os.Exit(2)
	}
	pdf, err := finance.GeneratePDF(finance.Invoice{
		ClubName:       "Eksempel Båtlag",
		OrgNumber:      "999 888 777",
		ClubAddress:    "Postboks 12, 5000 Bergen",
		Website:        "eksempelbatlag.example",
		TreasurerEmail: "kasserer@eksempelbatlag.example",
		MemberName:     "Kari Nordmann",
		MemberAddress:  "Sjøveien 4, 5003 Bergen",
		InvoiceNumber:  1042,
		IssueDate:      time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		DueDate:        time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC),
		KID:            "000010420019",
		BankAccount:    "1234.56.78903",
		Lines: []finance.InvoiceLine{
			{Description: "Vintersesong 2026/2027, opplag på land", Quantity: 1, UnitPrice: 3000},
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[1], pdf, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
