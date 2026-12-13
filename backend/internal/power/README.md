# power

Power outlets on the docks, who each outlet is assigned to, and the kWh each outlet used ([ACC-16](../../../docs/adr/accounting.md#acc-16-power-is-billed-per-kwh-at-cost-plus-a-club-markup-from-the-harbor-masters-readings)). The HTTP layer is `handlers/power.go`; this package holds the rules. Tables: migration 000147 ([database.md](../../../docs/developer/database.md)). User guide: [docs/user/power-billing.md](../../../docs/user/power-billing.md).

## Outlets and assignments

- An outlet has a `label`, unique per club whatever its case. `CreateOutlet` with an empty label makes a **placeholder** outlet: the next free `U-NNN` (three digits, then more), found under a per-club advisory lock (`power_outlet_label:<club>`). The number continues after the highest `U-` label in the club, real or placeholder.
- `UpdateOutlet` with a new label clears `is_placeholder`: a label typed by a person is the real ID.
- An outlet has at most one active assignment (`released_on IS NULL`, a partial unique index). `AssignOutlet` refuses an assigned or inactive outlet; `ReleaseOutlet` sets `released_on`. An assigned outlet cannot be made inactive.
- Every write locks the outlet row first (`lockOutlet`).

## Readings (`power_usage`)

A reading is the kWh an outlet used since its previous reading, on a reading date. `user_id` is the member the outlet was assigned to when the reading was entered; the reading bills that member even after the outlet moves to someone else.

`CreateUsage` (the quick entry) finds the outlet:

| The entry names | The member has | Result |
|---|---|---|
| an outlet assigned to the member | — | that outlet |
| a free, active outlet | — | assigns it to the member, then uses it |
| an outlet assigned to someone else | — | 409 `outlet_assigned` |
| no outlet | no active outlet | makes a placeholder outlet, assigns it from the reading date, uses it |
| no outlet | one active outlet | that outlet |
| no outlet | several | 409 `outlet_ambiguous` |

A reading dated before the chosen outlet's active assignment began is refused (`reading_before_assignment`), so it cannot bill the outlet's new holder. kWh is stored as entered (NUMERIC, 3 decimals, above 0, at most `MaxKWh`). A reading date after tomorrow is refused. One reading per outlet and date.

A reading with `invoice_id` set is billed and never changes: `UpdateUsage` and `DeleteUsage` lock the row and refuse it with `usage_billed`.

## Billing rounds (`billing.go`, BRY-722)

- **Settings** live on `clubs` (`power_markup_percent`, `power_min_invoice_amount`, `power_supplier_match`), defaults 0, 0 and empty: no club inherits another's choices.
- **A round** has a cost period. The first round takes a start date; later rounds start at the latest issued round's `period_end` (`start_fixed`). One draft per club. The round bills every unbilled reading with `reading_date <= period_end`, however old.
- **Cost** = the ticked bank rows + `manual_cost`. Candidates (`ListBankCandidates`) are the club's outgoing rows (`amount < 0`) whose `counterpart` or `description` contains the supplier text (case-blind, `strpos`, so no LIKE escaping), dated from `period_start` to `period_end` + 1 month (bills are paid after the usage month), not dismissed as `duplicate` or `superseded`. A row is in one round only; `SetRoundBankRows` replaces the set and stores each row's cost. Moving the period drops ticked rows outside the new window.
- **Supplier invoices** (`invoices.go`, BRY-737). Candidates (`ListInvoiceCandidates`) are the club's supplier invoices with an amount, with kWh or from a supplier whose invoices carry kWh (a cost-only invoice, such as a separate grid invoice, adds cost and no kWh), whose usage period (or invoice date, when it names none) overlaps the cost period (`invoiceOverlapSQL`; a partly covered month counts in full). `SetRoundInvoices` replaces the set, stores each invoice's amount and kWh, unticks this round's bank row that paid a ticked invoice, and refuses an invoice another round counts or whose bank row another round counts. The cost is bank rows + invoices + `manual_cost`; the purchased kWh is `purchased_kwh` when typed, else the invoices' kWh (`purchasedKWh`), and issue stores the one used. A bank row that paid a counted invoice is never cost (`coveredRowSQL`, on every read). Moving the period drops invoices that no longer overlap. `SetRoundInvoices` locks the invoices it ticks (`FOR SHARE`, id order), so a concurrent edit waits and then sees them counted. The preview warns `invoice_kwh_overlap` (`kwhOverlap`) when two ticked invoices with kWh bill overlapping usage and the round uses the invoices' kWh.
- **Rate**: `base_rate = round(cost / purchased_kwh, 5)` and `unit_price = round(base_rate × (100 + markup) / 100, 2)`, both in Postgres numeric (`rates`), so the result is exact and repeatable.
- **Counted bank rows stay put.** A row a round counts is kept by the bank re-imports, refused by Tildel's dismiss, and handed to its settled row by the provisional-row supersede (`accounting.InPowerRoundSQL`, `movePowerRoundCount`); the foreign key refuses a delete.
- **Preview** (`BuildPreview`): one line per reading that rounds to 1 kWh or more (a smaller one waits for the next round), quantity = `round(kwh)` (half up), amount in whole øre (`unit_price` in øre × kWh). A member whose total is 0 or under the minimum is `skipped` and keeps the usage. Billable members come first. An issued round's preview shows the readings still billed by it (`billing_round_id` with `invoice_id` set; a deleted draft faktura's readings drop out, see the trigger `power_usage_clear_round`) with its stored markup and minimum. `fingerprint` hashes the billed lines and the unit price; issue compares it.
- **Reading amounts** (`price.go`, BRY-760): `ListUsageAmounts` prices the readings of the Forbruk list, for `GET /admin/power/usage/amounts` (treasurer and admin only, `handlers.PowerAmountRoles`). A billed reading: `round(kwh)` × its round's stored `unit_price`, which is how issue made its faktura line (a line has no link to its reading, and the outlet label in its text can change). An unbilled reading: `round(kwh)` × `CurrentReadingPrice`, the draft round's unit price from `previewRates` (the preview's own start), else the latest issued round's unit price as an estimate. A reading after the draft's `period_end` is an estimate too, as a later round bills it. A reading of a member the draft's preview skips (under the minimum) is `waiting` and an estimate; `currentReadingPrice` takes this from `buildPreview`, not from a second rule. The reads that show what a member pays (`/rounds/{id}`, `/rounds/{id}/preview`, `/usage/amounts`) are for `PowerAmountRoles` only. Under 0.5 kWh: no amount, as no line. Both use `lineAmount` and `billedKWhSQL`, the preview's own, so the list and the preview cannot differ.
- **Issue** (`IssueRound`): see the invariant "A power reading is billed once, and a bank row counts in one power round". Each faktura is a draft (`sent_at` NULL) made by `accounting.CreateInvoiceTx`, with no PDF (the send path renders it), lines with category `electricity` (3130 Strøm at send) and no account or price item. `LineDescription` is the line text; a placeholder outlet label never appears and there is no MVA text (ACC-16).

## Common misses

- Compare member ids through `member()`, which returns the canonical id; the request's spelling may differ in case.
- A billing round never routes through `invoices_bulk.go`: its dedup is by category and fiscal period, which is wrong here; a round dedups by reading (`invoice_id`).
- A new refusal code needs a status in `handlers/power.go` (`powerStatus`, default 400), a row in [enums.md](../../../docs/developer/reference/enums.md#power-refusal-codes-no-column-bry-721), the `POWER_ERROR_CODES` list and `power.errors.<code>` in all 8 locale files.
