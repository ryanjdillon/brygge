# `finance/` — invoice data contract + PDF generation + KID

Pure helpers, no DB, no HTTP. Two main responsibilities: the `Invoice` data struct that `GeneratePDF` consumes, and the KID number format + check digit.

## Files

| File | What |
|---|---|
| `invoice.go` | `Invoice`, `Logo`, `OrgRecipient`, `InvoiceLine` data structs + `GeneratePDF(ctx, inv) ([]byte, error)` |
| `faktura_view.go` | `buildView`: maps an `Invoice` to `data.json` for the template, with every amount, date and label formatted; decides the document kind (faktura, credit note, zero, settled) |
| `faktura.typ` | The Typst template (embedded). Lays out `data.json`; formats nothing |
| `render.go` | Runs `typst compile` in a temp root: finds the binary and fonts, writes the files, tries the logos in order; `CheckRenderer` for the API start |
| `render_linux.go` | `limitChild`: the typst child's `RLIMIT_DATA` |
| `qr.go` | `qrSVG`: the Betal nå QR code as SVG (`github.com/boombuler/barcode`) |
| `format.go` | `formatNOK`, `formatDate`, `AddressLines`, `SplitAddress`, `NormalizeAccentColor`, `DefaultAccentColor` |
| `kid.go` | `GenerateKID(prefix, sequenceNumber, padding) string` + Luhn (mod-10) check digit |
| `line_category.go` | `LineCategorySQL` — the one expression for an issued invoice line's category: the line's stored category, then its price item's (see invariants) |
| `settled.go` | `SettledForMemberSQL` / `OwedByMemberSQL` / `IsDebtSQL` / `CreditedSQL` / `SettledForGLSQL` — the single definition of "is this invoice settled / still owed?", credit notes included (see invariants). Credit (BRY-749): `CreditedOreSQL` (what live credit notes credit of a faktura), `AppliedCreditOreSQL` / `AmountDueOreSQL` / `AmountDueSQL` (what is left to pay after applied credit), `CoveredByCreditsSQL`, and for a credit note `CreditUsableSQL` / `CreditAvailableOreSQL` (credit owed to the member that can still be applied) |

## Invoice data contract

```go
type Invoice struct {
    // Seller
    ClubName       string
    OrgNumber      string
    ClubAddress    string
    Website        string
    TreasurerEmail string
    Logos          []Logo  // in order of preference: site SVG, then faktura PNG/JPEG
    AccentColor    string  // "#rrggbb"; empty or invalid = DefaultAccentColor

    // Buyer (private). Used when OrgRecipient is nil.
    MemberName    string
    MemberAddress []string  // lines: "Sjøveien 4", "5003 Bergen"

    // Buyer (organization). When non-nil, replaces the private buyer block.
    OrgRecipient *OrgRecipient

    // Invoice details
    InvoiceNumber int
    IssueDate     time.Time
    DueDate       time.Time
    KID           string
    BankAccount   string
    PayURL        string  // the /betal/{token} page; prints the QR code

    // A credit note asks for nothing: see "Credit notes" below.
    CreditNote           bool
    CreditsInvoiceNumber int   // "Krediterer faktura N"; 0 = not linked
    CardRefund           bool  // CreditNote only: the amount went back to the card

    // A settled faktura asks for nothing either: see "Settled fakturas" below.
    Settled bool

    // Credit deducted from a faktura: see "Applied credit" below.
    AppliedCredits []AppliedCredit

    Lines []InvoiceLine
}

type Logo struct {
    Data []byte
    MIME string  // image/svg+xml, image/png or image/jpeg
}

type AppliedCredit struct {
    CreditNoteNumber int
    Amount           float64 // kr, positive
}

type OrgRecipient struct {
    Name          string
    OrgNumber     string
    Address       []string  // lines; SplitAddress turns the form's free text into them
    ContactPerson string    // Prints as "Att: <name>"
    TheirRef      string    // Prints as "Deres ref." with the dates
}

type InvoiceLine struct {
    Description    string
    SubDescription string
    Quantity       int
    UnitPrice      float64
}
```

`GeneratePDF(ctx, inv)` returns the PDF bytes or an error. The same input with the same typst and fonts gives the same bytes. Handlers never call it inside the numbering transaction: `ensureInvoicePDF` renders a committed faktura and stores the bytes in `invoices.pdf_data` (then S3).

## Renderer

`GeneratePDF` runs the [Typst](https://typst.app) CLI (BRY-739, [ACC-19](../../../docs/adr/accounting.md)) as a subprocess:

1. `buildView` formats everything in Go: amounts with `formatNOK`, dates as DD.MM.YYYY, labels in Norwegian. The template reads the result with `json("data.json")`, so text from the database is content, never Typst markup.
2. `compileFaktura` writes `faktura.typ`, `data.json`, the logo (`logo.svg|png|jpg`) and `qr.svg` into a fresh `os.MkdirTemp` directory and runs:

   ```
   typst compile --root <tmp> --ignore-system-fonts --font-path <fonts>
     --creation-timestamp <issue date> --pdf-standard a-2b
     --package-path <tmp>/packages --package-cache-path <tmp>/packages
     --diagnostic-format short <tmp>/faktura.typ <tmp>/out.pdf
   ```

   with a 10 s timeout per attempt under the caller's context, a 1 GiB `RLIMIT_DATA` on the child (set right after it starts), an environment of only `PATH=/nonexistent` and `HOME=<tmp>`, and stderr captured into the error. The flags are those of `typst compile --help` (typst 0.15.1). `--root` keeps the template and an uploaded SVG from reading any file outside the temp directory; the empty package paths keep Typst off the network. A "unknown font family" warning is an error.
3. `renderFaktura` tries `inv.Logos` in order. A logo over 2 MB, of an unknown type, or one Typst cannot read falls through to the next, then to no logo. Only a failure without a logo is returned.

**Where typst and the fonts come from.** `BRYGGE_TYPST` and `BRYGGE_FAKTURA_FONTS` (see [configuration.md](../../../docs/developer/configuration.md#faktura-pdf-renderer)), else the store paths `nix/package.nix` links into the deployed binary (`-X …/finance.typstBin`, `-X …/finance.fakturaFonts`; the strings make typst and the font directory runtime dependencies of the package), else `typst` on `PATH` (the fonts have no fallback). The font directory holds `Inter-Regular.ttf`, `Inter-SemiBold.ttf`, `Inter-Bold.ttf` and `DejaVuSansMono.ttf`, cut with fontTools at build time from nixpkgs' `inter` and `dejavu_fonts` to Latin, Latin-1, Latin Extended-A, General Punctuation, € ™ and the minus sign (all OpenType features kept), about 0.3 MiB. A character outside the set falls back to typst's built-in fonts. The nix dev shell exports both variables; the dev Dockerfile installs the typst 0.15.1 release binary and the Inter 4.1 TTFs, both checked by sha256 (DejaVu Sans Mono is built into typst). `CheckRenderer` runs `typst --version` and looks for Inter at API start; `cmd/api` stops when it fails.

**Tests** render through the real CLI and read the text back with `testutil/pdftext` (pdftotext). Both come from the dev shell; CI's Go tests run inside `nix develop`. A missing binary fails the test with a message that says what to set; nothing skips. Typst subsets fonts, so the content streams hold glyph ids, not text: check extracted text, never bytes or raw streams.

## Layout

A4 portrait, margins 25/20/15/26 mm (left/right/top/bottom). From the top:

- **Letterhead:** logo (15 mm high), club name, org number and address; the title (**Faktura** or **Kreditnota**) and **Nr. N** on the right.
- **Window zone** (fixed 77 mm high, so it is the same on every faktura): the return address line and the buyer block in the left envelope window (DIN 5008 B), the dates and "Deres ref." on the right.
- **Summary box** with the club's accent bar: what to pay and how ("Å betale", forfallsdato, "Til konto", KID), the KID note (`KIDFallbackTitle`/`KIDFallbackText`, BRY-689), and the Betal nå QR code on the right when `PayURL` is set. A credit note, settled or zero faktura shows its own stats and message here instead.
- **Lines**: description and sub-description, and the amount. "Antall" and "Pris" columns appear only when a line has a quantity other than 1. The header repeats on a new page, and the footer says "Side N av M" on a faktura of more than one page.
- **Footer**: the closing line ("Spørsmål om fakturaen? …") and the club's details.

No text mentions MVA (ACC-1, ACC-16).

## Building an invoice from DB rows

The handler builds an `Invoice` from:

1. Club seller fields — `loadClubInvoiceFields` (`handlers/invoices_bulk_actions.go`) reads `clubs.name`, `org_number`, `address`, `website_url`, `treasurer_email`, `site_logo_data`/`site_logo_mime`, `faktura_logo_data`/`faktura_logo_mime`, `faktura_accent_color` and `kid_check_method`; `sellerInvoice()` turns them into an `Invoice` with `Logos` in order
2. Bank account — `club_bank_accounts.account_number` where `is_default_for_invoices` (falls back to legacy `clubs.bank_account` for one release)
3. Buyer — `users.full_name` and `AddressLines(address_line, postal_code, city)` for private; `invoices.recipient_*` columns for organization, with `SplitAddress(recipient_org_address)`. A private faktura made with an address override prints that override (the form stores it in `recipient_org_address`)
4. Invoice metadata — `invoices.invoice_number`, `invoices.issue_date`, `invoices.due_date`, `invoices.kid_number`
5. Lines — `invoice_lines.description`, `sub_description`, `quantity`, `unit_price`
6. Document kind — `CreditNote` from `invoices.total_amount < 0`, `CreditsInvoiceNumber` from `credits_invoice_id` or else the faktura of the credit note's `refund_documents` row of kind `credit`, `CardRefund` from such a row (`refundCreditNoteSQL`), `Settled` from a `refund_documents` row of kind `refail_invoice` pointing at it (`refundRefailInvoiceSQL`)
7. Pay link — `PayURL` from `ensureFakturaOrderToken` (see "QR code" below), only for a faktura that is not voided
8. Credit — `CreditsInvoiceNumber` as above; for a credit note made from a faktura (`credit_reason` set) that is its faktura. `AppliedCredits` from `invoice_credit_applications` (`accounting.LoadAppliedCredits`)

See `handlers/invoices_bulk_actions.go:loadStoredInvoicePDF` for the canonical "rebuild Invoice from DB row" pattern.

## QR code

`PayURL` prints a QR code to the faktura's Betal nå page, `/betal/{token}`: the durable checkout order the faktura email links to. The payment is minted on that page, so the code never holds a provider link that expires. `GeneratePDF` prints it only on a faktura that asks for payment (not a credit note, not settled, total above 0). The caller decides the rest (BRY-741, ACC-20), with the email's rules: a member to bill, a provider configured, the total within `clubs.online_max_amount`, and a provider that charges that amount. See [invariants.md](../../../docs/developer/reference/invariants.md) "The faktura PDF's QR code is the email's pay link, under the same rules".

## Credit notes

A credit note is an invoice with a negative total, and it shares the faktura number series (`NextInvoiceNumberTx`), so `InvoiceNumber` is its number. `GeneratePDF` renders it from `Invoice.CreditNote`:

- title **Kreditnota** and **Nr. N**; the dates are **Kreditnotadato**, then **Krediterer faktura N** when `CreditsInvoiceNumber` is set, then "Deres ref." when set; the summary is **Kreditert beløp** (the absolute amount); the lines and "Sum kreditert" keep their negative amounts;
- no "Til konto", KID, forfallsdato, "Å betale" or QR code, and the message is "Ingen betaling kreves.";
- with `CardRefund`, the message adds that the amount is refunded to the card the payer used. Only a credit note a card refund issued (`refund_documents.kind = 'credit'`) sets it; a credit note made by hand says nothing about how the money moves.

`CreditNote` is the explicit signal, and callers set it: `HandleCreateInvoice` from the total it computes for the new faktura (`isCreditTotal`), and `loadStoredInvoicePDF` (regenerate, reissue KID, and the refund delivery's `ensureInvoicePDF`) from the stored `total_amount`. Bulk creation only makes fakturas. As a fail-safe, `GeneratePDF` also renders any negative line total as a credit note, so a caller that omits the flag never asks for a negative payment; `CardRefund` is never inferred and stays with the caller.

`CreditsInvoiceNumber` is read at render time, so a credit note linked by hand after it was made (**Motregn mot faktura**) shows the reference only after **Regenerer PDF**.

The faktura that nets to zero (every line exempted) is still a Faktura, with "Å betale 0,00 kr", the message "Ingen betaling. Fakturaen er fullt fritatt og er kun til orientering." and no payment details.

## Settled fakturas

The debit faktura a failed card refund issues is a Faktura (it is a debt on paper) but is paid in the same transaction that issues it, and its email says "Den er allerede betalt, og du skal ikke betale noe". `Invoice.Settled` makes the PDF say the same: the title, number and faktura date stay, the summary shows **Status: Betalt** and the amount instead of the payment details (no "Til konto", KID, forfallsdato, "Å betale" or QR code), and the message is "Ingen betaling kreves. Fakturaen er allerede betalt."

`Settled` is explicit and comes from the refund document, not from the invoice having a payment: an ordinary faktura that has been paid and is printed again as a copy keeps its payment block, because that PDF is the record of what was asked of the payer. A credit note and a zero-total faktura keep their own layouts whatever `Settled` says. `loadStoredInvoicePDF` sets it for regenerate, KID reissue and the refund delivery's `ensureInvoicePDF`; `HandleCreateInvoice` and bulk creation only make ordinary fakturas. A manual resend of such a faktura (it is issued already sent, so Send answers 409) goes through `invoiceMessage`, which is handed the marker read with the faktura and sends `email.RefundDocumentBody` instead of the usual email with a KID and pay link. Reminders, overdue lists, payables and pay-link totals already skip it, because its linked payment keeps it out of `finance.OwedByMemberSQL`.

The email that carries a credit note is `email.CreditNoteSubject` / `CreditNoteBody` (no KID, account, due date or pay link), chosen by `InvoiceHandler.invoiceMessage` for the send, resend and create-and-send paths, and by `RefundDocumentSender` for a refund's credit note.

## Applied credit

Credit from credit notes can be deducted from a faktura (BRY-749, `invoice_credit_applications`). `Invoice.AppliedCredits` lists it, oldest credit note first. The lines keep their full prices and the total row reads **Sum**; under it `buildView` adds one row per credit, "Fratrekk kreditnota NN" with the negative amount (`fakturaView.Deductions`, laid out by `faktura.typ`), then **Å betale** with the net (`DueLabel`, `Due`). The summary's "Å betale", the KID and the QR code ask for the net. When the credit covers the whole faktura, the summary is "Å betale 0,00 kr" with "Ingen betaling kreves. Kreditnotaen dekker hele fakturaen.", with no account, KID, KID note, forfallsdato or QR code (`coveredByCredit`, `showsQR`). A credit note ignores `AppliedCredits`.

`loadStoredInvoicePDF` reads it with `accounting.LoadAppliedCredits`, and checks the QR code against the amount due, so the PDF rendered after the commit (`HandleCreateInvoice`, `ensureInvoicePDF`), a regenerated PDF and the refund delivery all show it. When a credit note made from an unpaid faktura is applied to that faktura, `HandleIssueCreditNote` regenerates the faktura's PDF after its commit (the old one archived). The faktura and reminder emails list the same deductions under the lines and ask for the net (`InvoiceHandler.appliedCredits`).

## KID generation

```go
finance.GenerateKID("000", invoiceSeq, 1)
// → "00000004200X" (where X is the Luhn check digit)
```

The prefix is informational — used to namespace KIDs if a club has multiple billing streams. Length matters for total KID length (Norwegian banks accept 6-25 digits; we settle on ~12).

The last digit is always a Luhn (mod-10) check. `extractKID` in the accounting package validates Luhn on inbound bank rows to avoid false positives on arbitrary digit runs.

## Norwegian formatting helpers

PDF rendering uses Norwegian conventions throughout (`format.go`):

- Dates: `02.01.2006` (DD.MM.YYYY)
- Amounts: `3 000,00 kr` — no-break spaces (U+00A0) between thousands and before "kr", decimal comma, and a true minus sign (U+2212) for a negative amount: `−650,00 kr`. Rounded to whole øre first, so an amount that rounds to zero never prints a minus
- Account numbers: as stored (`xxxx.xx.xxxxx`), in DejaVu Sans Mono with the KID

The email templates have their own `formatNOK` in `email/templates.go`, which still writes `kr 1 234,50` with a hyphen-minus. Changing the emails is outside BRY-739; the two differ on purpose until it is decided.

## Invariants

- Invoice line snapshots are denormalized — once an invoice is created, updating the underlying `price_items.amount` does NOT change historical `invoice_lines`. The PDF reflects the prices at issue time.
- KIDs are unique per club (`idx_invoices_kid`). Sequence generation reserves the next number atomically.
- The PDF stored in `invoices.pdf_data` is the authoritative record sent to the recipient. Regeneration archives the prior bytes before overwriting (bokføringsloven §13). See [`../../../docs/developer/reference/invariants.md`](../../../docs/developer/reference/invariants.md).
- The PDF renders only from the pinned typst and fonts, never from host fonts; see invariants.md "The faktura PDF renders from pinned Typst and fonts, never from host fonts".

## Common changes

- **New layout element on the PDF** → add the value to `fakturaView` in `faktura_view.go`, formatted, and lay it out in `faktura.typ`. Never format in the template. Test it by extracted text (`testutil/pdftext`), and render the sample cases to PNG to look at it (`pdftoppm -png`)
- **New payment detail on the PDF or an invoice email** → hide it for a credit note too (`kindCreditNote`, `email.CreditNoteBody`), for a settled faktura (`kindSettled`, `email.RefundDocumentBody`) and for a zero faktura (`kindZero`); none must prompt a payment
- **New invoice field** (e.g. payment terms text) → add to the `Invoice` struct, the DB column, the `loadStoredInvoicePDF` reload path, and the `HandleCreateInvoice` and `createBulkInvoice` construction sites. Don't forget the archive path test (it'd silently drop the new field otherwise).
- **New file the template reads** → write it into the temp root in `compileFaktura`; Typst reads nothing outside it
- **Typst upgrade** (nixpkgs bump) → render the sample cases and compare, and move the dev Dockerfile's pinned release and sha256 to the same version
- **New weight or script in the template** → add the face or the Unicode range to `fakturaFonts` in `nix/package.nix` and to the dev Dockerfile
- **New KID format** → edit `GenerateKID` and `extractKID` together; the parser must accept what the generator emits

## Common misses

- A buyer address passed as one joined string prints ", " when a part is empty. Pass lines (`AddressLines`, `SplitAddress`).
- A test that inflates content streams to find text sees nothing on a Typst PDF: use `pdftext.Text`/`Plain`.
- A long name wraps inside the 85 mm window field, so a text check of the whole name fails; check its parts.
- A number in proportional figures looks unspaced ("1000,64 kr"): wrap amounts in `tab()` in the template. `pdftext.Words` gives word boxes for a spacing test.
- Rendering inside a transaction that holds the numbering lock: render after the commit with `ensureInvoicePDF`.
