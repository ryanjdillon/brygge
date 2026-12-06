# supplierinvoice

The invoices the club pays to its suppliers (BRY-730, project P-BRY-97): supplier, invoice number, dates, usage period, amount, KID, optional kWh and the PDF. The HTTP layer is `handlers/supplier_invoices.go`; this package holds the rules. Tables: migration 000149 ([database.md](../../../docs/developer/database.md)). User guide: [docs/user/supplier-invoices.md](../../../docs/user/supplier-invoices.md).

## Suppliers

- A supplier has a `name` (unique per club, case-blind), an `account_code` (the expense account its invoices book to, `''` until set; `checkExpenseAccount` accepts only an active `expense` account of the club) and a `parser_key` (the parser that recognises its PDFs, `''` for none).
- No supplier is seeded. The first upload a parser recognises makes the club's supplier for that parser (`supplierForParser`): it takes the parser's `Name()`, or gives the parser key to a supplier the treasurer already added under that name, and gets the parser's `SuggestedAccount()` only when the club's chart has it as an active expense account.
- A supplier with invoices cannot be deleted (`supplier_has_invoices`).

## Invoices

- **One record per file and per number.** `pdf_sha256` is unique per club (`idx_supplier_invoices_pdf`) and `(club, supplier, lower(invoice_number))` is unique once both are set (`idx_supplier_invoices_number`). `CreateInvoice` and `UpdateInvoice` check first and answer `duplicate_pdf` / `duplicate_number` with `ExistingID`; the indexes are the last line of defence. The handler checks the hash before it stores the PDF, so a duplicate file is never uploaded.
- **The PDF** is stored under `clubs/<club>/supplier-invoices/<uuid>-<name>.pdf` before the row is inserted; a refused insert deletes the object. `GET …/{id}/pdf` serves only keys under the club's folder.
- **Status is derived** (`statusSQL`), never stored: `booked` when the linked bilag is posted; `incomplete` when the supplier, number, invoice date, due date or amount is missing (`Missing` lists them); `reference` when the invoice date is in a reference year (`accounting.ReferenceDateSQL`); else `unmatched`.
- **Manual entry** (`UpdateInvoice`) replaces every field, sets `parse_source = manual`, and refuses a booked invoice (`invoice_booked`). A period needs both ends. A KID keeps digits only (spaces dropped). Amounts round to øre, kWh to 3 decimals.
- `DeleteInvoice` refuses a booked invoice; the handler then deletes the PDF.

## Common misses

- A new refusal code needs a status in `handlers/supplier_invoices.go` (`supplierInvoiceStatus`, default 400), a row in [enums.md](../../../docs/developer/reference/enums.md#supplier-invoice-refusal-codes-no-column-bry-730) and the SPA's error words in all 8 locale files.
- Compare ids with `id::text = lower($n)`: the request's spelling may differ in case.
