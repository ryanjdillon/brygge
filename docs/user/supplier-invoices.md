# Booking supplier invoices (inngående fakturaer)

> Audience: the club treasurer. This guide covers the bills the club pays: power, insurance, repairs, software. It shows how they get into the books in Brygge today, where to keep the PDF, and what is planned.

Brygge has no supplier register and no inbox for supplier invoices yet. A supplier invoice enters the books through the bank. Pay it in the online bank and import the bank statement. Then book the outgoing payment to a cost account in **Tildel**.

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
5. Click **Tildel** on the account.

Brygge posts the bilag at once, dated the bank date: debit the cost account, credit the bank account. The row leaves **Tildel**.

Book supplier invoices one row at a time. If you select several rows, the one **Beskrivelse** goes on every bilag.

**There is no undo in the app today** (BRY-735). The row has no **Angre** once it leaves **Tildel**. The **Bilag** page refuses to annul a bilag that is linked to a bank row. If you picked the wrong account, correct it with a new bilag:

1. On the **Bilag** page, click **Nytt bilag**.
2. Use the same date. Debit the right account and credit the wrong account, with the same amount.
3. In **Beskrivelse**, name the bilag you correct, for example "Retting av bilag 412: feil konto".
4. Click **Poster**.

To book the row again from scratch, ask the developer.

Rules that apply:

- The year must exist and be open. A closed year refuses the booking.
- A row marked **Mulig par** seems to belong with another row, for example a refund from the same supplier. Book them together; see [Rows that belong together](faktura.md#rows-that-belong-together-mogleg-par).
- A refund from a supplier is an incoming row. For an incoming row, **Lag bilag** lists only income accounts. If the refund shows **Mulig par** with its payment, book the two rows together. Then you can pick any account except a bank account and 1500 Kundefordringer.
- **Lag bilag** records no MVA amount. The documented model for momskompensasjon needs the MVA per cost (see [vat.md](vat.md#momskompensasjon-vat-compensation)).

### A reference year

A year kept in the club's previous system is a reference year in Brygge. Its incoming rows are hidden. Its outgoing rows wait under the **Referanseår** filter in **Tildel**. Book each one to a cost account with **Lag bilag**, or **Avvis** it if it is not a cost. This gives the year's momskompensasjon the right costs. See [Moving from a previous system](migrating-from-previous-system.md#the-year-before-the-cutover).

## 4. Keep the PDF

Bokføringsloven requires documentation for each booking. In Brygge a bilag holds one voucher file: PDF, JPEG, PNG, WebP or HEIC, up to 10 MB.

Today the app attaches a voucher only to a bilag you make with **Nytt bilag** on the **Bilag** page. The field is **Bilag / Kvittering**. The bilag that **Lag bilag** makes in **Tildel** has no upload button. The server accepts a first voucher on a posted bilag from a treasurer or an admin. It asks for a fresh authenticator code. No screen offers it yet. A voucher on a posted bilag is never replaced, and a reference year takes none.

Until a button exists:

1. Keep the PDF in the club's document archive.
2. Name the file with the bilag number and the supplier, for example `bilag-412-fjordkraft-123456.pdf`. The bilag number shows on the **Bilag** page.
3. Put the supplier's invoice number in the bilag's **Beskrivelse**, so the auditor can find the PDF from the bilag.

Do not make a second bilag with **Nytt bilag** for an invoice you booked in **Tildel**. That books the cost twice.

A bilag with a voucher shows a paperclip on the **Bilag** page. Click it (**Vis bilag / kvittering**) to open the file.

## Getting PDFs from a supplier portal: Fjordkraft Min Bedrift

Many suppliers keep invoices in a customer portal. Fjordkraft's business portal is **Min Bedrift**. Fjordkraft's public pages confirm these points:

- You see all the company's invoices when you log in to Min Bedrift. You can also get energy reports there. ([Fjordkraft: Hvor finner jeg faktura](https://www.fjordkraft.no/bedrift/kundeservice/sporsmal-og-svar/hvor-finner-jeg-faktura/), read 2026-12-06.)
- Min Bedrift has an invoice overview that you can sort by period, due date, payment status or amount. You can invite the club's accountant. ([Fjordkraft: Funksjoner i Min Bedrift](https://www.fjordkraft.no/bedrift/min-bedrift/funksjoner/), read 2026-12-06.)
- Fjordkraft has a page for invoice copies. ([Fjordkraft: Fakturakopi](https://www.fjordkraft.no/bedrift/min-bedrift/fakturakopi/), read 2026-12-06.)

The public pages do not name the menus. Check in the portal for these steps:

1. Open the invoice list (it may be **Faktura → Alle fakturaer**). Download the PDF of each invoice for the year.
2. Look for an account statement (it may be **Last ned kontoutdrag**). It lists every invoice and payment, so you can check that no invoice is missing.
3. Look under **Rapporter** for consumption per month in kWh. The power support application needs the kWh (see [vat.md](vat.md#frivillig-strømstøtte-power-support)).

Then name each PDF as in [Keep the PDF](#4-keep-the-pdf). Owner task: KBL-44.

## Planned

These are planned and do not exist yet:

- **Supplier invoice record** (BRY-730): a record per supplier invoice in Brygge, with its PDF.
- **Batch upload with matching** (BRY-731): upload many supplier PDFs at once. Brygge matches each one to its bank row in **Tildel**.
- **Cost report per supplier** (BRY-732): costs per supplier and account, over several years.

## Related

- [faktura.md](faktura.md#reconciliation-tips) — Tildel, bank import and reconciliation in depth
- [vat.md](vat.md) — MVA status and momskompensasjon, which reads the costs you book here
- [migrating-from-previous-system.md](migrating-from-previous-system.md) — reference years
