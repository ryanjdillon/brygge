# Booking supplier invoices (inngående fakturaer)

> Audience: the club treasurer. This guide covers the bills the club pays: power, insurance, repairs, software. It shows how they get into the books in Brygge, and where the PDF is kept.

A supplier invoice enters the books through the bank. Pay it in the online bank and import the bank statement. Then book the outgoing payment to a cost account. There are two ways:

- **Many invoices with PDFs:** upload the PDFs on the **Inngående fakturaer** tab. Brygge reads them, finds the bank payment for each one, and books the ones you confirm, with the PDF attached. See [Upload invoices in a batch](#5-upload-invoices-in-a-batch).
- **One payment at a time:** book the row in **Tildel** with **Lag bilag**. See [Book the payment in Tildel](#3-book-the-payment-in-tildel).

## 1. Pay the invoice in the online bank

Pay the invoice as usual, with the supplier's KID or invoice number. Brygge does not make payments.

Save the invoice PDF in the club's archive when you pay it. You need it later (see [Keep the PDF](#4-keep-the-pdf)).

## 2. Import the bank statement

1. In the online bank, export the statement as CSV. Export up to **yesterday**; see [Export bank statements up to yesterday](faktura.md#export-bank-statements-up-to-yesterday).
2. Open **Regnskap → Bank og Vipps** and the **Import** tab.
3. On the **Bankkontoutskrift** card, choose the **Bankkonto** and the file. Click **Last opp**.

Brygge skips rows it already has, so a file that overlaps an earlier one is safe. If the file's own account number belongs to another registered account, Brygge switches to that account and tells you.

Supplier payments are outgoing rows. Brygge never books an outgoing row to a cost account by itself, so each one waits in **Tildel**.

## 3. Book the payment in Tildel

1. Open the **Tildel** tab. Find the row by the supplier's name, the text or the amount in the search box.
2. Click **Lag bilag** on the row.
3. Pick the cost account. The search box finds accounts by number, name or price item. For an outgoing row it lists only cost accounts. Type part of the account number or a word from its name.
4. Check the **Beskrivelse**. It starts filled with the bank text. Change it to name the supplier and the invoice number, for example "Fjordkraft faktura 123456, mars".
5. Click **Tildel** on the account. Brygge asks for your authenticator code if it has not asked recently.
6. Brygge shows **Kontroller bilaget**: the account, the description, the net and every bank row that the bilag links, with date and amount. Nothing is posted yet.
7. Optional: choose the invoice PDF or a photo of the receipt in **Faktura eller kvittering**.
8. Click **Bekreft**. To change the account or the description, click **Tilbake**. To stop, close the dialog: nothing is posted.

On **Bekreft**, Brygge posts the bilag, dated the bank date: debit the cost account, credit the bank account. Then it attaches the file you chose. The row leaves **Tildel**.

Book supplier invoices one row at a time. If you select several rows, the one **Beskrivelse** goes on every bilag.

If you picked the wrong account, undo the bilag with **Angre bilag** and book the row again; see [Undo a booking](#undo-a-booking-angre-bilag).

Rules that apply:

- The year must exist and be open. A closed year refuses the booking.
- A row marked **Mulig par** seems to belong with another row, for example a refund from the same supplier. Book them together; see [Rows that belong together](faktura.md#rows-that-belong-together-mogleg-par).
- A refund from a supplier is an incoming row. For an incoming row, **Lag bilag** lists only income accounts. If the refund shows **Mulig par** with its payment, book the two rows together. Then you can pick any account except a bank account and 1500 Kundefordringer.
- **Lag bilag** records no MVA amount. The documented model for momskompensasjon needs the MVA per cost (see [vat.md](vat.md#momskompensasjon-vat-compensation)).

### A reference year

A year kept in the club's previous system is a reference year in Brygge. Its incoming rows are hidden. Its outgoing rows wait under the **Referanseår** filter in **Tildel**. Book each one to a cost account with **Lag bilag**, or **Avvis** it if it is not a cost. This gives the year's momskompensasjon the right costs. See [Moving from a previous system](migrating-from-previous-system.md#the-year-before-the-cutover).

## 4. Keep the PDF

Bokføringsloven requires documentation for each booking. In Brygge a bilag holds one voucher file: PDF, JPEG, PNG, WebP or HEIC, up to 10 MB.

- A bilag booked from **Inngående fakturaer** gets the invoice PDF as its voucher. Nothing more to do.
- A bilag you make with **Nytt bilag** on the **Bilag** page takes a file in the field **Bilag / Kvittering**.
- A bilag you make with **Lag bilag** in **Tildel** takes a file in the confirm step, in **Faktura eller kvittering**. Brygge posts the bilag first and then attaches the file. If the upload fails, the bilag stays posted without a voucher and Brygge tells you. If you book several rows that are not one group, each row gets its own bilag, and each bilag gets a copy of the file.
- A bilag that **Lag bilag** made without a file has no upload button. Upload the invoice PDF on **Inngående fakturaer** and confirm it against the same bank payment: Brygge links the invoice to that bilag and attaches the PDF when the bilag has no voucher. It does not book a second time.

A voucher on a posted bilag is never replaced, and a reference year takes none.

Do not make a second bilag with **Nytt bilag** for an invoice you booked in **Tildel**. That books the cost twice.

A bilag with a voucher shows a paperclip on the **Bilag** page. Click it (**Vis bilag / kvittering**) to open the file.

## 5. Upload invoices in a batch

Open **Regnskap → Bank og Vipps** and the **Inngående fakturaer** tab. You need the treasurer or admin role. Each button asks for your authenticator code first. Board members can see the list but not change it.

### Upload

1. Drop the PDFs on the upload area, or click it and choose them. Many at once is fine. Each file is at most 10 MB.
2. Click **Last opp**.

Brygge tells you how many it stored, how many it read automatically, and how many were stored already. A file uploaded twice, or a second invoice with a number the supplier already has, is not stored again. A file that is not a PDF, or is too large, is listed with the reason.

Brygge reads the text in the PDF. It knows the layout of these suppliers:

| Supplier | Suggested cost account | Brygge reads |
|----------|------------------------|--------------|
| Fjordkraft | 6300 Strøm og oppvarming | number, invoice date, due date, usage period, amount, KID, kWh |
| Telia | 6800 Telefon og internett | number, invoice date, due date, amount, KID |
| Tryg (insurance) | 6500 Forsikring | number, invoice date, due date, usage period, amount, KID |
| Norengros | 6600 Kontorrekvisita | number, invoice date, due date, amount, KID |
| Knappen Sjø | 6100 Vedlikehold bryggeanlegg | number, invoice date, due date, amount, KID |
| ØyVAR | 7790 Andre driftskostnader | number, invoice date, due date, usage period, amount, KID |

The first invoice from a known supplier adds the supplier. Under **Leverandører**, Brygge suggests the cost account in the table when your chart of accounts has it. The suggestion is only a start: check it, change it if the invoice is for something else, and click **Lagre** once. Nothing is booked until you have saved the supplier's cost account.

Some details:

- **Tryg reminders:** a reminder ("1. Purring") is not read. It has its own invoice number and repeats the amount of an invoice you already have, with a late fee and interest. The reminder PDF is stored with the status **Må fylles ut**. Delete it, or keep it as the document for the late fee. When you pay the reminder, book the bank row in **Tildel**.
- **Norengros KID:** some invoices print a dash at the end of the KID ("1234567890-"). Brygge cannot store that KID. It leaves the KID empty, and the invoice number finds the payment instead.
- **Telia KID:** Telia uses your customer number as the KID, so it is the same on every invoice. The invoice number tells the invoices apart.

A scanned PDF has no text, and a supplier that is not in the table is not known yet. Such an invoice gets the status **Må fylles ut**.

### Fill in what is missing

1. In the list, click **Rediger** on an invoice with **Må fylles ut**. The list shows which fields are missing.
2. Click **Åpne PDF-en** to see the invoice.
3. Choose the supplier, and type the invoice number, the dates and the amount to pay. The usage period, KID and kWh are optional. The kWh is used by [power billing](power-billing.md).
4. Click **Lagre**.

Add a supplier that is not in the list with **+ Ny leverandør** in the form, or under **Leverandører** at the bottom of the tab. Choose its cost account there too. A supplier without a cost account cannot be booked: **Bokfør valgte** stays off and names the supplier until you save an account.

### Group the supplier's payments in Tildel

Under **Leverandører**, each supplier also has two optional fields. Click **Lagre** after you change them.

- **Kontonummer leverandøren får betalt til:** the account numbers you pay the supplier to, separated by commas. Copy them from the invoice. Brygge keeps the digits only, so `1234.56.78903` and `12345678903` are the same account.
- **Navnetreff i banktransaksjonen:** a piece of the name the bank shows for the payment, for example `TELIA`. Use it when the bank file has no account number. It is at least 3 characters, and case does not matter.

An outgoing row in **Tildel** paid to one of the account numbers shows in a section for the supplier. A row with no matching account number shows there when the recipient name contains the name match. If two suppliers match the same row, the row stays in the flat list. The section header shows the supplier, the number of rows and their sum. Click the header to open it. **Velg alle** ticks every row in the section.

**Lag bilag** on rows of one supplier shows **Leverandørens konto** first: the supplier's cost account. Brygge does not choose it for you. Click **Tildel** on it, check **Kontroller bilaget** and click **Bekreft**.

### Confirm the matches

Under **Avstem mot bankbetalinger**, Brygge proposes a bank payment for each invoice that waits. A payment fits when:

- it is an outgoing payment of exactly the invoice amount,
- its date is from 7 days before to 30 days after the due date,
- it is not dismissed, and pays no other invoice.

A payment with the invoice's KID comes first, then one with the invoice number in the bank text, then the date nearest the due date. A payment goes to one invoice only.

The labels on each proposal tell you why it fits: **KID stemmer**, **Fakturanummer i banktekst**. **Allerede bokført som bilag N** means you booked the payment in **Tildel** before; confirming links the invoice to that bilag. **En annen betaling passer like godt** means two payments fit equally well: check it before you tick it.

1. Tick the proposals to book. The clear ones are ticked already.
2. Click **Bokfør valgte**. The dialog shows the number and the total.
3. Click to confirm.

Each invoice is booked like **Lag bilag** in **Tildel**: debit the supplier's cost account, credit the bank account, dated the bank date, with the text "Supplier faktura number, period". The PDF becomes the bilag's voucher. The payment leaves **Tildel**. Brygge never books an invoice you have not confirmed.

A proposal that can no longer be booked is listed with the reason, for example a closed year or a supplier without a cost account. The others are booked.

An invoice with no proposal waits. Import the next bank statement, and Brygge tries again when you open the tab.

To undo a booking, or a link to the wrong payment, use **Angre bilag**; see [Undo a booking](#undo-a-booking-angre-bilag).

### Statuses

| Status | Meaning |
|---|---|
| **Må fylles ut** | A field the booking needs is missing: supplier, invoice number, invoice date, due date or amount. |
| **Venter på bank** | Complete. It waits for its bank payment and your confirm. |
| **Referanseår** | The invoice date is in a reference year. Brygge keeps the PDF and the data for cost analysis, but does not book it. Book that year's costs in **Tildel** as before. |
| **Bokført** | A posted bilag books it. The list shows the bilag number. It cannot change or be deleted until you undo the bilag with **Angre bilag**. |

## Undo a booking (Angre bilag)

A booked bank row has left **Tildel**. To undo its booking (a wrong account, or an invoice linked to the wrong payment):

1. Open the **Bilag** page (**Admin → Accounting → Journal entries**) and find the bilag by its number or text.
2. Click **Angre bilag**: the undo icon in the row, or the button when you open the bilag. Brygge asks for your authenticator code.
3. Read the dialog. It lists the bilag that will be reversed (number, date, amount), the bank rows that go back to **Tildel**, and the supplier invoices that can be matched again.
4. Click **Angre bilaget**.

Brygge never deletes a posted bilag. It adds a reversing bilag in the same year, and both stay in the books. The bank row goes back to **Tildel**. A supplier invoice linked to the bilag goes back to **Venter på bank**, with its PDF, and the match proposals offer it again. Book the row again in **Tildel**, or confirm the invoice's proposal on **Inngående fakturaer**. Brygge's automatic booking does not book the row again by itself.

If the payment was booked as a refund pair (the outgoing side of a refund for a payment that came in), both bilag of the pair are reversed. The incoming payment waits under **Refusjoner** again.

The undo is refused, with the reason in the dialog, in a closed year, when a power billing round counts the payment (remove it from the draft round first), and in the other cases listed in [faktura.md](faktura.md#undo-a-booked-bank-row-angre-bilag). Then correct the booking with a new bilag:

1. On the **Bilag** page, click **Nytt bilag**.
2. Debit the right account and credit the wrong account, with the same amount, in an open year.
3. In **Beskrivelse**, name the bilag you correct, for example "Retting av bilag 412: feil konto".
4. Click **Poster**.

## Getting PDFs from a supplier portal: Fjordkraft Min Bedrift

Many suppliers keep invoices in a customer portal. Fjordkraft's business portal is **Min Bedrift**. Fjordkraft's public pages confirm these points:

- You see all the company's invoices when you log in to Min Bedrift. You can also get energy reports there. ([Fjordkraft: Hvor finner jeg faktura](https://www.fjordkraft.no/bedrift/kundeservice/sporsmal-og-svar/hvor-finner-jeg-faktura/), read 2026-12-06.)
- Min Bedrift has an invoice overview that you can sort by period, due date, payment status or amount. You can invite the club's accountant. ([Fjordkraft: Funksjoner i Min Bedrift](https://www.fjordkraft.no/bedrift/min-bedrift/funksjoner/), read 2026-12-06.)
- Fjordkraft has a page for invoice copies. ([Fjordkraft: Fakturakopi](https://www.fjordkraft.no/bedrift/min-bedrift/fakturakopi/), read 2026-12-06.)

The public pages do not name the menus. Check in the portal for these steps:

1. Open the invoice list (it may be **Faktura → Alle fakturaer**). Download the PDF of each invoice for the year.
2. Look for an account statement (it may be **Last ned kontoutdrag**). It lists every invoice and payment, so you can check that no invoice is missing.
3. Look under **Rapporter** for consumption per month in kWh. The power support application needs the kWh (see [vat.md](vat.md#frivillig-strømstøtte-power-support)).

Then upload the PDFs on the **Inngående fakturaer** tab (see [Upload invoices in a batch](#5-upload-invoices-in-a-batch)). Owner task: KBL-44.

A Fjordkraft Bedrift invoice ("Strøm og nettleie") shows the energy from Fjordkraft and the grid rent (nettleie) from the local grid company on one invoice, each with its own lines, plus fees such as a paper invoice fee, and 25 % MVA on all of it. The amount to pay is the total with MVA and fees. Brygge stores that amount, and the kWh of the energy lines.

## Planned

- **Cost report per supplier** (BRY-732): costs per supplier and account, over several years.
- More suppliers that Brygge reads automatically. Until then, fill in the fields by hand.

## Related

- [faktura.md](faktura.md#reconciliation-tips) — Tildel, bank import and reconciliation in depth
- [vat.md](vat.md) — MVA status and momskompensasjon, which reads the costs you book here
- [migrating-from-previous-system.md](migrating-from-previous-system.md) — reference years
- [power-billing.md](power-billing.md) — a billing round can take its cost and kWh from the invoices stored here
