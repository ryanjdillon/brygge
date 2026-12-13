# supplierinvoice

The invoices the club pays to its suppliers (BRY-730, project P-BRY-97): supplier, invoice number, dates, usage period, amount, KID, optional kWh and the PDF. The HTTP layer is `handlers/supplier_invoices.go`; this package holds the rules. Tables: migration 000149 ([database.md](../../../docs/developer/database.md)). User guide: [docs/user/supplier-invoices.md](../../../docs/user/supplier-invoices.md).

## Suppliers

- A supplier has a `name` (unique per club, case-blind), an `account_code` (the expense account its invoices book to, `''` until set; `checkExpenseAccount` accepts only an active `expense` account of the club) and a `parser_key` (the parser that recognises its PDFs, `''` for none).
- No supplier is seeded. The first upload a parser recognises makes the club's supplier for that parser (`supplierForParser`): it takes the parser's `Name()`, or gives the parser key to a supplier the treasurer already added under that name. Its `account_code` stays empty: the API shows the parser's `SuggestedAccount()` as `suggested_account` (only when the club's chart has it as an active expense account), the SPA prefills it, and nothing books until the treasurer saves an account (`supplier_account_missing`).
- A supplier with invoices cannot be deleted (`supplier_has_invoices`).
- A supplier's link rule (BRY-762, migration 000155) puts Tildel's outgoing rows under it: `bank_accounts` (creditor account numbers, stored as digits only by `accounting.NormalizeBankAccount`, 6 to 34 digits, at most 10, `invalid_bank_account`) and `counterpart_match` (3 to 100 characters or `''`, `invalid_counterpart_match`). An update that leaves either field out keeps the stored value, so an older client does not wipe the rule. The link itself is `accounting.LinkSupplier`: an exact `to_account` match first, else a case-blind substring of the counterpart (the description when the row has no counterpart); a rule that two suppliers satisfy links neither. The accounting package reads the `suppliers` table directly, because this package imports accounting.

## Invoices

- **One record per file and per number.** `pdf_sha256` is unique per club (`idx_supplier_invoices_pdf`) and `(club, supplier, lower(invoice_number))` is unique once both are set (`idx_supplier_invoices_number`). `CreateInvoice` and `UpdateInvoice` check first and answer `duplicate_pdf` / `duplicate_number` with `ExistingID`; the indexes are the last line of defence. The handler checks the hash before it stores the PDF, so a duplicate file is never uploaded.
- **The PDF** is stored under `clubs/<club>/supplier-invoices/<uuid>-<name>.pdf` before the row is inserted; a refused insert deletes the object. `GET …/{id}/pdf` serves only keys under the club's folder.
- **Status is derived** (`statusSQL`), never stored: `booked` when the linked bilag is posted; `incomplete` when the supplier, number, invoice date, due date or amount is missing (`Missing` lists them); `reference` when the invoice date is in a reference year (`accounting.ReferenceDateSQL`); else `unmatched`.
- **Manual entry** (`UpdateInvoice`) replaces every field, sets `parse_source = manual`, and refuses a booked invoice (`invoice_booked`). A period needs both ends. A KID keeps digits only (spaces dropped). Amounts round to øre, kWh to 3 decimals.
- `DeleteInvoice` refuses a booked invoice; the handler then deletes the PDF.

## Reading the PDF (BRY-731)

- `ExtractText` reads the text layer with [`github.com/ledongthuc/pdf`](https://github.com/ledongthuc/pdf) (pure Go, BSD-3, no external program). That reader gives every glyph of one show-text operator the operator's start point when the font has no width table, so `pageLines` rebuilds the lines itself: glyphs at one point form a run, runs on one baseline (2 pt tolerance) form a line, left to right with two spaces between runs, lines top to bottom, pages split by a form feed. At most 10 pages and 256 KiB of text. A reader error or panic is `ErrNoText`, and the invoice is stored for manual entry.
- **The reader runs in a child process** (`isolate.go`). A hostile PDF can make the reader loop for ever (a Pages node whose Kids name itself, an object stream that Extends itself) or inflate a stream without bound, and `recover()` stops neither. The API re-runs its own binary with the hidden subcommand `pdftext` (`MaybeRunTextChild`, first in `main`), the PDF on stdin, an empty environment, and reads the text on stdout (at most 320 KiB). The child sets `RLIMIT_DATA` 1 GiB and `RLIMIT_CPU` 30 s (Linux; `RLIMIT_AS` would also count the Go runtime's address reservations and fails at random); the parent kills it after 15 s. A killed or failed child stores the invoice for manual entry with `parse_error` `timeout` or `failed` (`no_text` for a scan or a file the reader cannot open). The vendored reader is not patched. Tests: a self-referencing Pages tree and a stream that inflates to an array of 150 million numbers (`isolate_test.go`; the test binary is the child, through `TestMain`).
- `Parsers` are tried in order; the first whose `Detect` is true fills the fields (`Parse`), which `sanitizeFields` then cleans so a misread field cannot block the row. `parse_source` is `parsed`.
- **Fjordkraft** (`fjordkraft.go`): detected by "Fjordkraft AS" and "Fakturanummer:". The invoice number is the one after "Fakturanummer:" (the grid company's own invoice number on the same invoice has no colon). KID, due date and amount come from the payment table (header `KID-nummer  Kontonummer  Trekkdato|Forfallsdato  Beløp kr` and the line under it); the amount falls back to the first "Sum inkl. mva" (page 1, with the fees). kWh is the sum of the "Din strømpris" lines, else the summary's whole "Forbruk". The usage period is the earliest start to the latest end of the line periods, and the end is made inclusive (a line period `01.06.26 - 01.07.26` with "30 dager" is June). The tests use a synthetic invoice in the same layout (`fjordkraft_test.go`), also drawn as a PDF.

## Supplier parsers (BRY-742)

One file per supplier; each file's comment shows the layout with made-up numbers. `parsehelp.go` holds what they share: `hasOrgNr` (org.nr with or without spaces, not inside a longer digit run), `group`/`dateGroup`/`amountGroup`, `cleanKID`, `periodSpan`, `tableRow` (a header line and the values under it) and `nokAmount` (a regexp for "1 234,50" and "1.234,50"). `parseNOK` accepts a dot as thousands separator when the number has a comma. Detect uses the org.nr first; Telia's text has no supplier name and Tryg's "Org nr" is the customer's, so those two use other labels (see below).

| Parser key | Detected by | Account | Notes |
|------------|-------------|---------|-------|
| `telia` | org.nr 981 929 055, "Kundenummer/KID", "Fakturanummer: INV…" | 6800 Telefon og internett | KID is the customer number (same on every invoice). Fields from the payment table, with "Å betale" as the amount fallback. No period. |
| `tryg` | "Tryg Forsikring" (return address), "KID-nummer", "Fakturanummer" | 6500 Forsikring | Amounts use a dot for thousands. Period from the product lines. |
| `norengros` | org.nr 948 617 919 and "norengros" | 6600 Kontorrekvisita | The chart has no cleaning or consumables account. A KID that ends in "-" (check digit 10) is left empty. |
| `knappensjo` | org.nr 882 104 192 and "Knappen Sjø" | 6100 Vedlikehold bryggeanlegg | The KID is the first number of the giro slip. The amount has a no-break space. |
| `oyvar` | org.nr 985 345 899 and "ØyVAR" | 7790 Andre driftskostnader | The chart has no water or waste account. KID and amount from the payment table. Period from the "from-to" lines. |

- **Tryg reminders are refused.** A reminder ("1. Purring", also "Påminnelse" and "Inkassovarsel" as a line of its own) has its own invoice number, the earlier invoice's amount plus a late fee and interest, and names the earlier invoice only in "Tidligere varslet beløp faktura nr". Read as an invoice it would be a second cost for one premium. `Detect` is false, so the PDF is stored for manual entry. The bank row that pays it is booked in Tildel.
- The accounts are suggestions from the seeded NS 4102 chart (`accounting/kontoplan.go`); the treasurer confirms each once.
- **Two reader fixes came with these parsers.** `ExtractText` trims NUL bytes after the last `%%EOF` (Norengros pads its files; the reader needs `%%EOF` at the end). When a page has no text of its own, `formGlyphs` (`formtext.go`) reads the page's Form XObjects (Visma Business draws the whole invoice in one; the vendored reader does not follow `Do`). It runs a small interpreter for `q Q cm BT Tm Td Tj TJ` only and reads strings as Latin-1.
- Tests use made-up text in each layout (`parsers_test.go`) and a hand-built PDF with a Form XObject. Never put a real invoice, number or name in a test.

## Matching and booking (BRY-731)

- `Proposals` lists every unmatched invoice with the best free bank row (`candidateSQL`; ranked by `score`: KID in the row 4, invoice number in its text 2, an unbooked row 1, then the date nearest the due date). `assign` gives each row to one invoice, best pairs first. `Ambiguous` marks an equal free alternative. Nothing is stored.
- `Confirm` books one pair; see the invariant "A supplier invoice books only on confirm, through the Tildel path, once". The bilag text is `bookingText`: "Supplier faktura Number, dd.mm.yyyy–dd.mm.yyyy".
- **Undo (BRY-735, ACC-22).** «Angre bilag» on the bilag (`accounting.UnassignBankRow`) unlinks every invoice booked on the bilag or paid by its row (`journal_entry_id`, `bank_import_row_id`, `booked_at`, `booked_by` back to NULL; PDF and fields kept), in the undo's transaction, so the invoice is a proposal again. It is audited `supplier_invoice.released`. The undo is refused while a power billing round counts the invoice or its row. This package never unbooks on its own.
- A reference-year invoice (by its invoice date) or bank row is never proposed or booked. The issue asked for the record and PDF to be kept but not booked; the year's costs are still booked in Tildel's Referanseår mode.

## Common misses

- A new refusal code needs a status in `handlers/supplier_invoices.go` (`supplierInvoiceStatus`, default 400), a row in [enums.md](../../../docs/developer/reference/enums.md#supplier-invoice-refusal-codes-no-column-bry-730) and the SPA's error words in all 8 locale files.
- Compare ids with `id::text = lower($n)`: the request's spelling may differ in case.
