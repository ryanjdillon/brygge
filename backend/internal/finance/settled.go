package finance

import (
	"fmt"
)

// An invoice is "settled" in two different senses, and every caller must
// pick the right one rather than writing its own payment_id check:
//
//   - Settled for the member: the member owes nothing more. True once the
//     bank/Vipps reconciliation has linked a payment (payment_id), as soon as
//     a provider webhook has captured a pay-link payment (online_paid_at — the
//     settlement that sets payment_id lags by days), when the invoice is
//     voided, when its credit notes credit all of it (CreditedSQL), or when
//     credit applied from credit notes covers all of it (CoveredByCreditsSQL).
//     Reminders, KID reissue, the member payables page and checkout totals
//     use this, so a member who just paid is never chased.
//   - Settled for the GL: a payment is linked (payment_id). Bookkeeping and
//     reconciliation use this, because online_paid_at alone has not cleared
//     the receivable yet.
//
// A credit note (negative total) is never a debt: it is money the club owes
// back, so "is the member chased for this?" is OwedByMemberSQL, which also
// requires the invoice to be a debt.

// SettledForMemberSQL returns a SQL predicate that is true when the member
// owes nothing on the invoice. alias is the invoices table alias ("" for an
// unaliased invoices table).
func SettledForMemberSQL(alias string) string {
	p := col(alias)
	return fmt.Sprintf("(%[1]spayment_id IS NOT NULL OR %[1]sonline_paid_at IS NOT NULL OR %[1]sstatus = 'voided' OR %[2]s OR %[3]s)",
		p, CreditedSQL(alias), CoveredByCreditsSQL(alias))
}

// CreditedOreSQL returns a SQL expression for the øre the invoice's live
// credit notes credit: those linked to it (credits_invoice_id: a full credit
// link, or credit notes made from it for part of it, BRY-749) plus those
// card refunds issued for it (refund_documents, kind 'credit'). The
// invoices_credit_within_total trigger keeps it at or below the total.
func CreditedOreSQL(alias string) string {
	r := ref(alias)
	return fmt.Sprintf(`((SELECT COALESCE(SUM(round(-lcn.total_amount * 100)), 0) FROM invoices lcn
	   WHERE lcn.credits_invoice_id = %[1]sid AND lcn.status <> 'voided')
	 + (SELECT COALESCE(SUM(rd.amount_ore), 0) FROM refund_documents rd
	      JOIN invoices rcn ON rcn.id = rd.credit_invoice_id AND rcn.status <> 'voided'
	     WHERE rd.invoice_id = %[1]sid AND rd.kind = 'credit'))::bigint`, r)
}

// CreditedSQL returns a SQL predicate that is true when the invoice is
// credited in full: its live credit notes (CreditedOreSQL: linked by hand,
// made from it, or issued by card refunds) add up to its total. Credit
// notes for part of it alone never make it credited; what they leave is
// still owed, or was paid already.
func CreditedSQL(alias string) string {
	r := ref(alias)
	return fmt.Sprintf(`(%[1]stotal_amount > 0 AND %[2]s >= round(%[1]stotal_amount * 100))`, r, CreditedOreSQL(alias))
}

// AppliedCreditOreSQL returns a SQL expression for the øre of credit applied
// to the invoice from live credit notes (invoice_credit_applications,
// BRY-749): credit carried to the member's next faktura, or a credit note
// made from an unpaid faktura applied to that faktura.
func AppliedCreditOreSQL(alias string) string {
	r := ref(alias)
	return fmt.Sprintf(`(SELECT COALESCE(SUM(ica.amount_ore), 0) FROM invoice_credit_applications ica
	   JOIN invoices ican ON ican.id = ica.credit_note_id AND ican.status <> 'voided'
	  WHERE ica.invoice_id = %[1]sid)::bigint`, r)
}

// AmountDueOreSQL returns a SQL expression for what the payer is asked to
// pay on the invoice, in øre: its total less the credit applied to it.
// The PDF's "Å betale", the KID payment amount and every online payment use
// it; the GL books the full total.
func AmountDueOreSQL(alias string) string {
	return fmt.Sprintf("(round(%stotal_amount * 100)::bigint - %s)", ref(alias), AppliedCreditOreSQL(alias))
}

// AmountDueSQL is AmountDueOreSQL in kr, as a numeric.
func AmountDueSQL(alias string) string {
	return fmt.Sprintf("(%s::numeric / 100)", AmountDueOreSQL(alias))
}

// CoveredByCreditsSQL returns a SQL predicate that is true when credit
// applied to a debt invoice covers all of it, so nothing is left to pay.
func CoveredByCreditsSQL(alias string) string {
	r := ref(alias)
	return fmt.Sprintf(`(%[1]stotal_amount > 0 AND %[2]s >= round(%[1]stotal_amount * 100))`, r, AppliedCreditOreSQL(alias))
}

// CreditAvailableOreSQL returns a SQL expression for the øre of a credit
// note (alias) not yet applied to a live faktura and not paid back (0 once
// paid back). Use it with CreditUsableSQL, which says whether the credit
// may be applied at all.
func CreditAvailableOreSQL(alias string) string {
	r := ref(alias)
	return fmt.Sprintf(`(CASE WHEN %[1]scredit_paid_back_at IS NOT NULL THEN 0::bigint ELSE
	   round(-%[1]stotal_amount * 100)::bigint
	 - (SELECT COALESCE(SUM(cua.amount_ore), 0) FROM invoice_credit_applications cua
	      JOIN invoices cut ON cut.id = cua.invoice_id AND cut.status <> 'voided'
	     WHERE cua.credit_note_id = %[1]sid) END)`, r)
}

// CreditUsableSQL returns a SQL predicate that is true for a credit note
// (alias) whose credit the club owes the member and may carry to another
// faktura (BRY-749): a live, sent credit note made from a faktura by the
// credit-note flow (credit_reason is set only there; credit notes linked by
// hand, BRY-342, never count), not paid back, with a posted invoice_sync
// entry, not issued by a card refund (the refund paid it back), and the
// faktura it credits was paid (or is covered by credit), so the credit is
// not still settling it.
func CreditUsableSQL(alias string) string {
	r := ref(alias)
	return fmt.Sprintf(`(%[1]stotal_amount < 0 AND %[1]sstatus <> 'voided' AND %[1]ssent_at IS NOT NULL
	 AND %[1]simport_source IS NULL AND %[1]scredits_invoice_id IS NOT NULL
	 AND %[1]scredit_reason IS NOT NULL AND %[1]scredit_paid_back_at IS NULL
	 AND NOT EXISTS (SELECT 1 FROM refund_documents urd WHERE urd.credit_invoice_id = %[1]sid)
	 AND EXISTS (SELECT 1 FROM journal_entries uje
	              WHERE uje.club_id = %[1]sclub_id AND uje.source = 'invoice_sync'
	                AND uje.source_id = %[1]sid::text AND uje.status = 'posted')
	 AND EXISTS (SELECT 1 FROM invoices uo
	              WHERE uo.id = %[1]scredits_invoice_id
	                AND (uo.payment_id IS NOT NULL OR uo.online_paid_at IS NOT NULL
	                     OR %[2]s <= 0)))`, r, AmountDueOreSQL("uo"))
}

// IsDebtSQL returns a SQL predicate that is true for an invoice the member
// can owe money on, i.e. not a credit note.
func IsDebtSQL(alias string) string {
	return fmt.Sprintf("(%stotal_amount > 0)", col(alias))
}

// OwedByMemberSQL returns a SQL predicate that is true when the member still
// owes money on the invoice: it is a debt and not settled for the member.
// Overdue lists, reminders and the payables page use this.
func OwedByMemberSQL(alias string) string {
	return fmt.Sprintf("(%s AND NOT %s)", IsDebtSQL(alias), SettledForMemberSQL(alias))
}

// OpenReceivableSQL returns a SQL predicate that is true when the invoice's
// receivable can still be cleared by a payment: a debt that is not voided,
// not credited, not covered by applied credit and has no payment linked. Unlike OwedByMemberSQL it ignores
// online_paid_at, because the online charge that set it is exactly the
// payment that clears the receivable (ePayment order reconciliation).
// Automatic matching of *other* money (bank KID, invoice number, payer name)
// must use OwedByMemberSQL instead, so a second payment for a faktura already
// captured online is left for a human rather than booked twice.
func OpenReceivableSQL(alias string) string {
	p := col(alias)
	return fmt.Sprintf("(%s AND %sstatus <> 'voided' AND %spayment_id IS NULL AND NOT %s AND NOT %s)",
		IsDebtSQL(alias), p, p, CreditedSQL(alias), CoveredByCreditsSQL(alias))
}

// SettledForGLSQL returns a SQL predicate that is true when a payment has
// been linked to the invoice, i.e. the receivable is cleared.
func SettledForGLSQL(alias string) string {
	return fmt.Sprintf("(%spayment_id IS NOT NULL)", col(alias))
}

// ImportedReceivableOpenSQL returns a SQL predicate that is true when the
// invoice's receivable exists in Brygge's GL, so a payment or credit note may
// credit 1500 for it (BRY-386). A Brygge faktura always qualifies. An
// imported one (import_source set) was never booked by Brygge, so it
// qualifies only when either
//
//   - a posted opening balance (source 'opening_balance') in the faktura's
//     club debits 1500 and is dated on or after the faktura's issue date (it
//     can only carry receivables that existed by then) and on or before
//     bookingDateExpr, the date the payment or credit note is booked; or
//   - the faktura has its own posted invoice_sync entry.
//
// bookingDateExpr is a SQL date expression such as "$3::date",
// "CURRENT_DATE" or a subquery. The account code is the receivables account
// (accounting's receivablesAccountCode); finance can't import accounting.
func ImportedReceivableOpenSQL(invAlias, bookingDateExpr string) string {
	r := ref(invAlias)
	return fmt.Sprintf(`(%[1]simport_source IS NULL
	 OR EXISTS (SELECT 1 FROM journal_entries ob_je
	              JOIN journal_lines ob_jl ON ob_jl.journal_entry_id = ob_je.id
	              JOIN accounts ob_a ON ob_a.id = ob_jl.account_id
	             WHERE ob_je.club_id = %[1]sclub_id AND ob_je.source = 'opening_balance'
	               AND ob_je.status = 'posted' AND ob_a.code = '1500' AND ob_jl.debit > 0
	               AND ob_je.entry_date >= %[1]sissue_date AND ob_je.entry_date <= (%[2]s))
	 OR EXISTS (SELECT 1 FROM journal_entries is_je
	             WHERE is_je.club_id = %[1]sclub_id AND is_je.source = 'invoice_sync'
	               AND is_je.source_id = %[1]sid::text AND is_je.status = 'posted'))`,
		r, bookingDateExpr)
}

func col(alias string) string {
	if alias == "" {
		return ""
	}
	return alias + "."
}

// ref qualifies a column for use inside a correlated subquery, where an
// unaliased outer table must be named explicitly.
func ref(alias string) string {
	if alias == "" {
		return "invoices."
	}
	return alias + "."
}
