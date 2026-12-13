# Strøm: outlets, readings and billing

Audience: the harbor master (havnesjef), who enters the readings, and the treasurer, who bills them. The page is **Admin → Havn → Strøm**. Every board member can open it; only the roles below can change it.

The decisions behind the billing are in [ACC-16](../adr/accounting.md#acc-16-power-is-billed-per-kwh-at-cost-plus-a-club-markup-from-the-harbor-masters-readings).

## Who does what

| Tab | Who can change it |
|---|---|
| **Uttak** (outlets) | Harbor master, admin |
| **Forbruk** (readings) | Harbor master, admin |
| **Avregning** (billing) | Treasurer, admin. Shown only when the accounting module is on. Each action asks for a fresh two-factor code. |

What a member pays (the amounts on Forbruk, a round's preview and its fakturas) is shown to the treasurer and the admin only. The other board members, the harbor master included, see the kWh.

## Uttak: outlets

Each power outlet (søyle or uttak) on the dock has an ID and is assigned to one member at a time.

- **Nytt uttak** registers an outlet. Leave the ID empty if the outlet has no ID yet: Brygge gives it a placeholder ID (`U-001`, `U-002`, …). A placeholder ID never shows on a faktura.
- **Rediger** sets the real ID when it is known. The placeholder mark goes away. You can also add a note or make an outlet inactive. Release an outlet before you make it inactive.
- **Tildel** assigns a free outlet to a member, from a date. If the member already has another outlet, the dialog offers to release that one on the same date. Keep the box ticked when the member moved.
- **Frigjør** ends the assignment today. Readings already entered still bill the member they were entered for.
- **Historikk** shows who had the outlet and when.

## Forbruk: readings

Enter one line from the havnesjef's list at a time:

1. Pick the member.
2. Enter the kWh used since the previous reading. A decimal comma is fine (`312,5`).
3. Enter the reading date. The date stays for the next line, because a list is usually read on one day.
4. Select **Lagre avlesning**.

If the member has no outlet, Brygge makes a placeholder outlet and assigns it to the member. If the member has more than one outlet, pick the outlet.

An outlet has one reading per date. A reading dated before the member got the outlet is refused: enter it for the member who had the outlet then, or correct the assignment date. When the quick entry gives a member a new outlet, the assignment starts on the reading date, so old lists can be entered. You can change or delete a reading until a faktura has billed it. The list shows **Ufakturert** for readings not billed yet, and the faktura number for billed ones.

### Beløp: what a reading costs

The treasurer and the admin see a **Beløp (kr)** column: what each reading costs the member. The harbor master and the other board members see the kWh only. The column is there when the accounting module is on.

- **A billed reading** shows the amount of its faktura line.
- **An unbilled reading** shows its kWh, rounded to whole kWh as on the faktura, times the price per kWh of the open billing round. That is the price the round's preview shows (cost ÷ purchased kWh, plus the markup, in whole øre).
- **≈ (anslag)** marks an estimate. When the open round has no cost or purchased kWh yet, or there is no open round, the list uses the last issued round's price, and every unbilled amount is an estimate. A reading dated after the open round's end date is also an estimate, because a later round bills it.
- **Venter til neste avregning** shows under an estimate when the open round's preview leaves the member out because their total is under the minimum per faktura. The reading waits for the next round, and the price can change by then.
- **–** shows when no round has a price yet, and for a reading under 0.5 kWh: it has no faktura line until the next reading adds to it.

Above the list, Brygge shows the price per kWh it used and where it comes from: the open round, or the last round and its period.

## Avregning: the billing round

The treasurer bills the readings about two times a year.

### Settings

- **Påslag (%)**: added to the power cost per kWh. It builds savings for maintenance; the money stays in the club. Default 0.
- **Minstebeløp per faktura (kr)**: no faktura under this amount. The member's readings wait for the next round. Default 0.
- **Strømleverandør i banktekst**: for example `Fjordkraft`. Outgoing bank rows that contain this text are offered as the power cost.

### Make a round

1. **Kostnadsperiode.** The first round needs a start date. Later rounds start where the previous round ended. The round bills every unbilled reading up to the end date, also older ones, at this round's price.
2. **Strømkostnad.** Take the cost from one or more of these:
   - **Inngående fakturaer** (the best source): the supplier invoices stored on the **Inngående fakturaer** tab under **Regnskap → Bank og Vipps** (see [supplier-invoices.md](supplier-invoices.md#5-upload-invoices-in-a-batch)). Brygge lists every stored invoice with an amount whose usage period overlaps the cost period, when it has kWh or comes from a supplier whose invoices carry kWh; a month that only partly overlaps counts in full. Tick them. Their amounts are the cost and their kWh the purchased kWh, so you type nothing. An invoice without kWh (shown as **bare kostnad**) adds its cost and no kWh: enter a separate grid company invoice that way, with the kWh field empty, so the same power is not counted twice. An invoice counts in one round only, and a counted invoice cannot change its amount, kWh or period, or be deleted. Invoices from a reference year count too: they are stored but not booked.
   - **Bank rows**: the supplier's outgoing payments. A ticked row cannot be dismissed in **Tildel**, and a bank re-import keeps it. Brygge shows outgoing rows in the period and one month after it, because bills are paid after the month. A bank row can count in one round only.
   - **Manual cost**, with a note.

   Do not count one payment twice. When you tick an invoice, the bank row that paid it is unticked, because the invoice is the cost now; that row cannot be ticked while the invoice counts. A row that paid an invoice in another round cannot be ticked here.
3. **Innkjøpte kWh.** Leave it empty to use the ticked invoices' kWh; the page shows the sum. Otherwise enter the kWh the club bought in the period, from Elhub (Min side). A typed number wins over the invoices. If two ticked invoices with kWh bill the same months (an energy invoice and a grid invoice that both carry kWh), the preview warns that the kWh may be counted twice: untick one, clear the kWh on the grid invoice, or type the purchased kWh.
4. **Forhåndsvisning.** Select **Lagre og oppdater forhåndsvisning**. Brygge shows:
   - the cost per kWh (cost ÷ purchased kWh) and the price per kWh (plus the markup, in whole øre);
   - billed kWh against purchased kWh (the difference is the club's own use and losses);
   - each member's faktura, one line per reading: "Strøm, forbruk til avlesning 14.10.2025: 312 kWh", with the outlet ID when it is a real ID;
   - the members under the minimum. Their readings wait for the next round. A reading under 0.5 kWh also waits: it has no line until the next readings add to it.
5. Pick the due date and select **Lag fakturautkast**. Brygge makes one draft faktura per member. The readings are then billed and cannot change.

Send the drafts from **Faktura**, as other fakturas. They book to 3130 Strøm when you send them. The fakturas show no MVA, because the club is not MVA-registered.

If you delete a draft faktura, its readings become unbilled again and go into the next round.

## VAT and power support

The member faktura shows no MVA, because the club is not MVA-registered. The billing round always uses the gross power cost. Frivillig strømstøtte does not cover power that the club bills on to members, so when the club applies for it, leave out the kWh billed to members and claim only the club's own use. The round's billed kWh (shown under **Fakturert / innkjøpt** and on each issued round) is the number to leave out. See [vat.md](vat.md) for details.
