// Status of a faktura row from the admin list endpoint
// (GET /admin/financials/invoices), for the Faktura list and the member
// card's faktura history (BRY-759). The two answer different questions:
//
//   - rowPaidStatus (Faktura list chips) counts a faktura as paid once a
//     payment is linked (payment_id), a credit note credits it, or applied
//     credit covers it. A pay-link payment captured online but not settled
//     yet (online_paid_at only) stays waiting or past due there, with its
//     own "online received" badge, because the treasurer still has to see
//     the settlement land.
//   - historyStatus (member card) asks whether the member owes anything,
//     like finance.SettledForMemberSQL, so online_paid_at counts as paid.

export interface FakturaStatusRow {
  total_amount: number
  due_date: string
  status: string
  sent_at: string | null
  paid: boolean
  online_paid_at?: string | null
  credited_by_invoice_number?: number | null
  credit_state?: string | null
  amount_due?: number
  imported?: boolean
}

/** The paid-status chip of the sent and imported Faktura lists. */
export type PaidStatus = 'paid' | 'waiting' | 'past_due' | 'credit'

export function isCreditNote(d: Pick<FakturaStatusRow, 'total_amount'>): boolean {
  return Number(d.total_amount) < 0
}

// Credit deducted from it covers all of it (BRY-749).
function isCoveredByCredit(d: FakturaStatusRow): boolean {
  return Number(d.total_amount) > 0 && d.amount_due != null && d.amount_due <= 0
}

// A credit note is never a debt, and a faktura settled by one is settled
// like a paid one — neither may show as past due (BRY-342).
export function rowPaidStatus(d: FakturaStatusRow, today: Date = new Date()): PaidStatus {
  if (isCreditNote(d)) return 'credit'
  if (d.paid || d.credited_by_invoice_number != null) return 'paid'
  if (isCoveredByCredit(d)) return 'paid'
  return new Date(d.due_date) < new Date(today.toDateString()) ? 'past_due' : 'waiting'
}

/** One label for a faktura in the member's faktura history. */
export type HistoryStatus = 'paid' | 'open' | 'overdue' | 'credited' | 'credit_note' | 'voided' | 'draft'

/**
 * The status label of a faktura in the member card's history, or null for
 * an imported faktura whose paid status the previous system did not hand
 * over: the import stores only whether uni24 marked it "Kreditert"
 * (status voided). A payment or credit note linked to it later in Brygge
 * sets paid or credited.
 */
export function historyStatus(d: FakturaStatusRow, today: Date = new Date()): HistoryStatus | null {
  if (d.imported) {
    if (d.status === 'voided') return 'credited'
    if (isCreditNote(d)) return 'credit_note'
    if (d.credited_by_invoice_number != null) return 'credited'
    if (d.paid || d.online_paid_at || isCoveredByCredit(d)) return 'paid'
    return null
  }
  if (d.status === 'voided') return 'voided'
  if (!d.sent_at) return 'draft'
  if (isCreditNote(d)) return 'credit_note'
  if (d.credited_by_invoice_number != null || d.credit_state === 'refunded') return 'credited'
  // A captured online payment settles it for the member before the
  // settlement links payment_id (finance.SettledForMemberSQL).
  if (d.online_paid_at) return 'paid'
  switch (rowPaidStatus(d, today)) {
    case 'paid':
      return 'paid'
    case 'past_due':
      return 'overdue'
    default:
      return 'open'
  }
}

/** The Faktura view tab that lists a faktura, for a deep link to it. */
export function fakturaTab(d: Pick<FakturaStatusRow, 'status' | 'sent_at' | 'imported'>): 'drafts' | 'sent' | 'voided' | 'imported' {
  if (d.imported) return 'imported'
  if (d.status === 'voided') return 'voided'
  return d.sent_at ? 'sent' : 'drafts'
}
