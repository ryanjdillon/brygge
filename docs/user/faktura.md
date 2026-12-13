# Faktura — Brygge invoicing guide

> Audience: club treasurers and admins. This guide walks through the full life-cycle of a faktura in Brygge, from setting up the price catalogue once a year to sending invoices in bulk and reconciling payments.

The faktura system lives at **Admin → Faktura** (`/admin/accounting/faktura`). Pricing setup is at **Admin → Pricing** (`/admin/pricing`).

## Sending fakturas to members: the short path

1. Make the fakturas on the **Opprett** tab. Pick **Enkeltfaktura** for one recipient or **Gruppefaktura** for many. Brygge asks for your authenticator code first. New fakturas are drafts (**Kladder**).
2. Check each draft. Click **Forhåndsvis PDF** to see what the member gets.
3. Send the drafts with **Send** or **Send valgte**. Brygge emails the PDF and books the faktura.
4. Follow up on the **Sendt** tab. Use the **Forfalt** chip and **Send purring** for late payers.
5. Let Brygge match the payments. A bank payment with the KID, or a Vipps or card payment, is matched by itself. Assign the rest in **Tildel** (see [Reconciliation tips](#reconciliation-tips)).

Only a board member with the money role sees the **Opprett** tab.

### How the faktura reaches the member

Brygge sends every faktura and every reminder by email, with the PDF attached. The email has a **Betal nå** button when online payment is on for that faktura.

Brygge does not send eFaktura, EHF or paper post. For a member without email, use one of these:

- Click **Forhåndsvis PDF**, then print the PDF and post it yourself.
- Click **Kopier betalingslenke** (the link icon on the **Sendt** tab) and send the link by SMS or chat.

The PDF always shows the club's account number and the KID. The member can also pay in the online bank.

### What the faktura PDF shows

The top of the PDF shows the club's logo, name, org number and address, and the title (**Faktura** or **Kreditnota**) with its number. The member's name and address sit where the window of a standard envelope is, so a printed faktura can go straight into one. A box under them shows what to pay: **Å betale**, **Forfallsdato**, **Til konto** and **KID**, with a short note on what to do if the bank refuses the KID. The lines follow, then the total. Amounts are written the Norwegian way, as "3 000,00 kr". The PDF never mentions MVA.

- **Logo.** The PDF uses the club's website logo (the SVG uploaded in **Site settings**). When the club has none, it uses the **Faktura-logo** (PNG or JPEG) in **Økonomiinnstillinger**. When neither works, the PDF has no logo; a broken upload never stops a faktura.
- **Aksentfarge på faktura.** The coloured bar beside the payment box uses the club's colour. Set it in **Økonomiinnstillinger → Faktura → Aksentfarge på faktura**: pick a colour or type it as `#rrggbb`, then click **Lagre** (Brygge asks for a fresh TOTP). **Tilbakestill** goes back to Brygge's teal (#0e7c7b). Pick a dark colour, so it shows on white paper. The colour applies to PDFs made after the change; click **Regenerer PDF** to apply it to a faktura already made.
- **QR code (Betal nå).** When the faktura can be paid online, the payment box has a QR code. It opens the same **Betal nå** page as the button in the email. The code shows only when online payment is on and the amount is at most the club's limit for online payment (**Maksbeløp for nettbetaling**). A credit note, a faktura issued as already paid (**Status: Betalt**) and a faktura of 0 kr never have one.

### Reminders

Reminders are manual. Brygge does not send them on a schedule. Select fakturas on the **Sendt** tab and click **Send purring**. After the due date the text says "forfalt" instead of "ubetalt". Brygge skips fakturas that are paid. The column **Sist purring** shows when the last reminder went out. Brygge adds no reminder fee.

### Credit notes

Brygge makes a credit note by itself in two cases:

- You refund a card payment and choose **Krediter** (see [Krediter or Krev inn på nytt](#krediter-or-krev-inn-på-nytt)).
- A self-service join ends unpaid. This happens 60 days after the last step taken on the join (see [join.md](join.md)).

You make a credit note yourself with **Kreditnota** on a sent faktura, for part or all of it (see [Make a credit note from a faktura](#make-a-credit-note-from-a-faktura)). Use it when a faktura asked for too much, also when it is paid or its year is closed. The **Enkeltfaktura** form takes only positive prices. To cancel an unpaid faktura in an open year, you can also use **Annuller**. How credit notes look and how to link them to a faktura is in [Credit notes (kreditnotaer)](#credit-notes-kreditnotaer).

## Before you send anything

A faktura run depends on three pieces of data being in good shape. Verify them once a year, ideally before the spring billing cycle.

### 1. Fiscal period

Fakturas are bound to a fiscal period (typically one calendar year). Check at **Admin → Accounting** that the current year's period exists and is **open**. If you're rolling into a new year, create the new period there before generating any fakturas — the system refuses to write to a closed period.

Open the new year yourself, in time: Brygge's automatic booking never does it for you. A Vipps payment dated 1 January (or any date in a year without a period) that Brygge would book by itself stays in **Tildel**, counted as needing review (the automatic-booking summary shows counts only, not the reason), until you create the year. The payout sweep's summary does list the reason, **ingen regnskapsår for <år>**, for a deposit it cannot clear. You create the year on the **Bilag** page (**Admin → Accounting → Journal entries**): the bar at the top has **Opprett periode** (*Create period*). The next sync then books the payment in its own year, dated the day it was paid. If you may run the sync (treasurer or site admin), Brygge runs it right after the year is created; a board member who creates the year sees a note instead, and the payments are booked at the next sync or bank upload. If the club has automatic booking switched on, Brygge also books them by itself at its next start or overnight, without anyone clicking sync. The same goes for bank payments: a bank upload or **Synkroniser** never opens the year either, so a KID payment, a transfer between the club's own accounts or (on the older Vipps model) a Vipps payout dated in a year without a period stays unbooked, and the upload or sync result says **Ingen regnskapsår for <år>** with the years to create. It is not listed as an error; the rows are booked at the first sync after you create the year. Booking a payment by hand in **Tildel** still opens the year for you, as before, and so does confirming a Vipps payout by hand on the older model. Showing the skipped reasons for automatic booking and order-linked payments in the results is tracked in BRY-579.

Brygge also emails you about it (BRY-575). Once an hour it checks for payments that its automatic booking would book but cannot, because their year has no fiscal period, or because the period is closed or locked. For each such year it emails the treasurer once (the address under the club's settings; without one, the board's notification address). It does not email about years before your books in Brygge started, or reference years.
- **Opprett regnskapsåret <år>**: the button opens **Bilag** with the create confirm for that year filled in. Confirm it, and the next sync books the waiting payments in their own year.
- **Regnskapsåret <år> er lukket – N betalinger venter**: the button opens **Bilag** and asks you to confirm who you are again (code or passkey), then to confirm reopening the year. After the next sync has booked the payments, close the year again.
- **Regnskapsåret <år> er låst**: a locked year cannot be reopened in Brygge. It has to be unlocked outside the app before the payments can be booked; the button only opens the year.

With automatic booking switched on, Brygge also checks after each of its automatic runs (at start and every night), so the email can come right after a run finds such a payment. If the condition has cleared by the time the email would go (you created or reopened the year, or booked the payments by hand), it is not sent. Each year and state is told once; closing a year again after reopening it tells you again if payments still wait. Only payments Brygge would actually book once the year is open are counted, so a payment that needs you in **Tildel** anyway (a KID that matches no open faktura, a Vipps payment when automatic Vipps booking is off) does not trigger the email. If you are logged out when you press the button, you are taken back to the page after logging in.

Create the new year **before** you close the old one: a Vipps settlement that straddles the year end books its fee in the old year, and if that year is closed first the payout sweep fails with **regnskapsperioden er lukket** until you reopen it.

### 2. Price items (Admin → Pricing)

Each line that can appear on a faktura is a **price item** with these fields:

| Field | What it does |
|---|---|
| **Category** | Groups items. `harbor_membership` (membership fee) and `slip_fee` (plassleie) are the two recognised by the member-list status chips. Other categories are free-form. |
| **Pricing kind** | `flat` (single amount, same for everyone) or `tiered` (amount varies by boat beam or length). |
| **Tier dimension** | Only for tiered items: `beam` or `length`. |
| **Tier min / max** | The range of beam/length (in metres) this row covers, inclusive of `min`, exclusive of `max`. Tiers must tile without overlap and **must cover the full range your boats span**, including small boats (e.g. a `0 – 2 m` tier is needed if any member has a sub-2m beam — otherwise their line is silently dropped at faktura time). |
| **Amount** | NOK per year for yearly items. |
| **Show in batch** | Must be on for the item to appear in the bulk-faktura modal. |
| **Audience** | `all` (default), `member`, or `non_member`. Lets you show the same service with two different prices on the public pricing page. |

**Retiring a price item.** You can only delete a price item that nothing has used yet. If it already appears on a faktura, an order or a QR poster, Brygge offers to **archive** it instead, meaning it's set to inactive. An archived item stays on old fakturas and in the accounts, but it no longer appears when you create fakturas, on the price list or in QR checkout, and its QR posters stop taking payments. Archived items are listed under **Arkiverte priser** below the active ones, which is collapsed by default. To bring one back, expand that section, edit the item and tick **Active**.

#### Tiered example — slip rental

For a plassleie that depends on slip width, create one row per beam tier, all in the same category (`slip_fee`):

```
Category    Kind     Dim    Min   Max   Amount    Description
slip_fee    tiered   beam   0     2.0   1200      Plassleie 0–2 m
slip_fee    tiered   beam   2.0   2.5   1500      Plassleie 2–2.5 m
slip_fee    tiered   beam   2.5   3.0   1800      Plassleie 2.5–3 m
slip_fee    tiered   beam   3.0   4.0   2200      Plassleie 3–4 m
```

The bulk-faktura flow picks one tier per member based on the beam of the boat assigned to their primary slip. If a member's boat falls outside every tier (e.g. you forgot the 0–2 m row), the line is dropped and you'll see a yellow warning banner in the result screen — see "Bulk faktura" below.

### 3. Members and slip assignments

Bulk faktura uses the member list as its input. Filters on that page (`Admin → Members`) let you narrow to who you actually want to bill:

- **Dock** — restrict to one section of the harbour.
- **Spot** — Permanent / Seasonal / None.
- **Notes** — `with` (review backlog) / `without` (default-clean members) / `any`.

Toggle the new **Membership** and **Slip rental** columns (Columns menu, top right) to see at a glance who's already been billed this period and who's still missing.

## Generating fakturas — bulk

Most clubs send one round of fakturas per year covering membership + plassleie. The bulk flow is:

### Step 1. Filter the member list

Open **Faktura → Opprett → Gruppefaktura**, or `Admin → Members` (**Medlemmer**). **Gruppefaktura** has a search box and the filters **Brygge**, **Båtplass** and **Notater**. The Members page has more filters. Apply filters so the rows in the table are exactly who you want to bill. Common slices:

- **Just permanent slip holders, no notes** → Spot=Permanent, Notes=without
- **A specific dock** → Dock=A

### Step 2. Select members

Tick the checkbox on each row you want to bill, or the header checkbox to select the whole page. The selection counter at the top right shows how many are picked.

### Step 3. Open the faktura dialog

Click **Opprett fakturaer** (on **Gruppefaktura**) or **Generer fakturaer** (on the Members page). The dialog **Generer fakturaer for N medlemmer** opens with:

- **Regnskapsår** (fiscal period) — defaults to the current year's open period.
- **Fast beløp** (left pane) — tick each `flat`-kind price item you want on every selected member's faktura. Common: dues / membership fee.
- **Plassleie** (right pane) — tick each tiered category. The system picks the right tier per member from their boat's beam. Common: slip_fee.
- **Forfallsdato** (due date) — defaults to ~30 days out.
- **Avansert → Tillat dobbeltfakturering av allerede fakturerte linjer** — leave OFF for normal use. ON only when you intentionally need to re-bill a line that was already invoiced this period (e.g. correcting an amount mid-year).

Click **Opprett kladder**.

### Step 4. Read the result panel

For each selected member you'll see one of:

- A row in the green **Created** table with the new faktura number, line count, and total.
- A row in the amber **Skipped** table with a reason (e.g. "no active slip assignment" for a non-slip-holder you accidentally included in a slip_fee run).

A yellow **warning banner** at the top appears if any *individual lines* (not whole invoices) were dropped from created fakturas — usually because a beam doesn't match any tier. Each affected faktura shows the drop reasons under its row. Common causes:

| Drop reason | Fix |
|---|---|
| `Plassleie 0–2m already invoiced (override available)` | The member already has a non-voided faktura for that price item this period. If correcting, use Advanced → Allow re-billing. |
| `beam 1.85m has no matching tier` | Pricing has a gap. Go to `Admin → Pricing` and add the missing tier (e.g. `0–2 m`). |
| `boat has no beam recorded` | Edit the member's boat in `Admin → Members → (member) → Boats` and fill in the beam. |
| `no active slip assignment` | Member has no slip — usually you didn't mean to bill them for slip_fee. Use the Spot filter to exclude. |

If the club has [role exemptions](#role-exemptions) set up, a review step comes first: it lists every line that would be exempted, per member and role. Untick any line that should be billed in full this time (a member with two boats gets one line per boat, so you can untick just one), then click **Generate**. Changing the exemption settings while a run is in progress doesn't affect that run. The result panel says how many lines were exempted. A yellow banner warns if exemptions are set up but no valid expense account is chosen; in that case nobody is exempted.

Fakturas land in **draft** state — generated but not yet sent.

## Role exemptions

Some clubs don't charge board members for certain things — for example slip rent for the treasurer. Set this up once in **Admin → Økonomiinnstillinger → Faktura → Fritak for roller**:

1. Each board role has its own row. Use **Legg til fritak…** to pick a whole price category (e.g. *Plassleie*) or a single price item.
2. Choose the **expense account** the waived amount is booked to (for example 5000, or an account the club creates for board benefits). It is required as soon as any exemption is set.
3. Click **Save** (you will be asked for your authenticator code).

Nothing is exempt until you add it. Changes are logged.

What the member gets: the faktura still lists the item at full price, followed by a line **"Fritak – <rolle>"** for the same amount with a minus sign. If everything on the faktura is exempt, the total is 0 kr: the PDF and email say there is nothing to pay, there is no KID or pay link, and the faktura never shows as overdue or gets reminders. A mixed faktura (say exempt slip rent plus normal dues) only asks for the dues. In the member portal a 0 kr faktura shows as **Ingenting å betale**. Credit notes are never given an exemption line.

In the accounts, the item's income is booked in full and the exemption is booked as an expense on the chosen account, so the reports show what the exemption costs the club.

Exemptions follow the member's roles **when the faktura is generated**. If someone leaves the board, remove the role in **Admin → Members**; their next faktura is billed normally. Single fakturas (**New faktura** on a member) apply exemptions too.

## Bank account setup — once per club

Before issuing any fakturas, register the club's bank accounts under `Admin → Economy → Settings → Bank accounts` (migration 000048 introduced this; the legacy single-field `Bank account` field in Site settings is kept as a deprecated fallback for one release).

Each account has:

- **Kontonummer** — Norwegian `xxxx.xx.xxxxx` format.
- **Role** — `drift` (operating), `hoyrente` (savings), or `other`. Semantic-only so far; future Vipps integration uses this to pick the merchant settlement account.
- **GL code** — the NS 4102 chart-of-accounts code (default 1920). Statement uploads bind to this.
- **Faktura default** — exactly one account per club can hold this flag. The faktura PDF prints this account's kontonummer.

Switching the faktura default takes effect on the next faktura issuance. **Already-sent fakturas keep the kontonummer that was printed at issue time** — that's the bokføringsloven §13 requirement for retaining what the recipient saw. If you need to correct an already-sent batch, use the bulk regenerate + purring flow described below.

## Reviewing and sending — Admin → Faktura

Open `Admin → Faktura`. Tabs: **Create**, **Drafts**, **Voided**, **Sent**, **Archive** (the [PDF archive](#pdf-archive)), and **Imported** (only when the club has fakturas imported from a previous system; see [Imported](#imported)).

### Drafts

Newly created fakturas. You can:

- **Preview the PDF** — click the row to open the modal, then "Download PDF".
- **Edit** — open the row, change line amounts/descriptions, save.
- **Delete** — drafts only; gone forever, including the assigned invoice number.
- **Send** — emails the PDF to the member, stamps `sent_at`, books the faktura in the accounts (DR 1500 / CR the income account of each line), and moves the row to the Sent tab. The send is idempotent — clicking send on an already-sent faktura returns a 409 from the server, so accidental double-clicks don't double-deliver. If the booking fails (for example because the accounting year is closed) the email still goes out and a message says why; fix the cause and run **Avstem periode** in Bilag to book it.
- **Copy emails** — comma-separated, deduplicated recipient emails land on the clipboard. Use when you want to paste into a personal Gmail/Outlook draft (e.g. heads-up that an automated message is on its way).

You can also tick multiple rows and use the **Send selected** button. The bulk-send loop is sequential and continues past any single failure, so a partial run will leave the failed rows still in Drafts where you can retry them.

### Sent

Fakturas that have been emailed. Filter chips at the top of the toolbar show **paid / waiting / past-due** counts so you can answer "how many fakturas in forfall?" at a glance.

Per-row actions:

- **Preview PDF** — current version.
- **Resend** — re-emails the stored PDF (no re-generation; just delivery).
- **Copy pay link** (link icon) — copies this faktura's durable pay link (`/betal/{token}`) to the clipboard so you can send it however you like (SMS, chat, read it out) — handy for members who don't cope with email or magic-link login.
- **History** (clock icon) — opens the **Previous PDF versions** popover. Every PDF that was overwritten by a regenerate is archived here with timestamp, who did it, and view/download links. See [PDF archive](#pdf-archive).
- **Void** — moves the row to Voided without deletion (audit trail preserved).

> **Per-member payables link.** For a member with several open fakturas, open them under `Admin → Members`, and use **Copy pay link** in their detail to get their personal `/betal/bruker/…` page. It lists *all* their open fakturas with a **Betal** button on each — no login — so a less technical member pays everything from one link. Already-paid and already-received (awaiting settlement) fakturas are hidden so nobody is asked to pay twice.

Bulk actions on the selection:

- **Copy emails** — same as Drafts; useful when emails are routing to spam and you want to send a personal heads-up before/after the automated send.
- **Send purring** — bulk reminder email. Skips already-paid rows automatically; uses the stored PDF as attachment. The reminder copy automatically shifts between "ubetalt" and "forfalt" tone based on the due date. The confirm dialog has an **Online payment link** choice: *Leave as set* (default — each invoice follows its own setting), *Include for all selected*, or *Bank transfer only*. The last two are saved on the selected invoices, so the choice also holds when the member opens the link later.
- **Regenerer PDF** — rebuilds `invoices.pdf_data` in place using the **current** club bank-account default. Invoice number, KID, dates, recipient, and lines stay identical. No email is sent. Each regenerate archives the prior PDF under [bokføringsloven §13](https://lovdata.no/lov/2004-11-19-73/§13) so the original is still retrievable.
- **Void** — same as per-row but for the selection.

> **Large payments → bank transfer.** To avoid payment fees on big invoices, set a **max amount for online payment** under `Admin → Economy → Settings`. It applies to Vipps and card alike. By default any invoice over that amount hides the pay buttons everywhere — on the faktura, on reminders, on the copy-link, and on the member's payables page — so the member pays by bank transfer (KID). Leave it empty for no limit.
>
> It's a default, not a hard rule: each Sent-tab row has a small **Online payment** selector — *Auto* (follow the amount limit), *On* (always offer, even over the limit), or *Off* (never) — so you can make an exception for a specific invoice either way.

> **What the member sees.** The faktura and reminder emails have a **Betal nå** button with the ways to pay online underneath ("Vipps", "Kort", or "Vipps eller kort", depending on what the club has set up). The button opens the faktura's pay page, which lists what is being paid. When both Vipps and card are set up, the member picks one there: **Vipps**, or **Kort · Apple Pay · Google Pay**; with only one there is a single button. Over the limit, or with online payment off, the page shows the account number and KID for bank transfer instead.
>
> The faktura and reminder emails also list what the faktura is for under **Gjelder**: each line with its description, the detail under it (such as the slip and boat) and its amount. Exemption lines show with a minus sign and a line of 0 kr shows as **kr 0,00**. After ten lines the email says how many more there are ("+ 3 til (se PDF-vedlegget)"); the attached PDF always has them all.

**Typical incident recovery flow** (we built this for the operator who issued a batch of fakturas with the wrong bank account):

1. Set the correct account as faktura-default under `Admin → Economy → Settings → Bank accounts`.
2. Sent tab → filter `Past due` and/or `Waiting` → select all.
3. **Regenerer PDF** — stored PDFs now carry the correct kontonummer; the prior PDFs are archived for the legal record.
4. **Send purring** — members receive the corrected PDF as a reminder.
5. **Copy emails** → paste into personal email → send a "heads-up, the reminder isn't spam" note.

### Voided

Read-only history of voided fakturas. Cannot be un-voided; create a new one if you need a corrected version. Voiding a sent faktura reverses its booking in the same step, so it nets to zero in the accounts. A faktura booked in a closed accounting year can't be voided; issue a credit note instead.

**Avstem periode** in Bilag is a repair step, not part of the normal flow: it books any sent faktura that is still missing from the accounts and reverses voided ones that are still booked. There is no separate "sync fakturas" step: a faktura is booked when you send it and reversed when you void it.

A bilag that Brygge booked by itself, with no person behind it, carries a blue **Automatisk** badge in the Bilag list and when you open it (hovering over it shows *Bokført automatisk av systemet*). Bilag you or another member of the board made never carry it.

### Imported

Fakturas imported from the club's previous system, kept for reference and payment status. They are the previous system's record, so Brygge doesn't change them: they can't be edited, sent, voided or deleted (the server refuses, and the list says why), and regenerate PDF and reissue KID skip them. They have no KID and were never booked in Brygge's accounts.

What you can do with them:

- see who paid and who still owes, and filter credit notes with the **Kreditnotaer** chip;
- link a credit note to the faktura it cancels ([Credit notes](#credit-notes-kreditnotaer));
- assign a payment to one in **Tildel**, once the opening balance is posted ([Payments for fakturas from the previous system](#payments-for-fakturas-from-the-previous-system)).

Which of them were still unpaid when the club switched to Brygge comes from the previous system's open-items list, not from bank matching. How a club gets there is in [Moving from a previous system](migrating-from-previous-system.md).

### Credit notes (kreditnotaer)

A credit note is a faktura with a negative amount. It is never a debt: it is never overdue, never reminded, and members see it as **Kreditnota**, not "ubetalt". The **Kreditnotaer** chip in the Sent and Importert lists filters them. A credit note has no due date: the list shows a dash in **Forfall**, and a credit note is never offered for **Send påminnelse** or **Ny KID**.

A credit note asks nothing of the person who gets it. Its PDF is headed **Kreditnota** with its number, and shows **Kreditnotadato**, **Krediterer faktura** (the faktura it credits, when it is linked) and the amount as **Kreditert beløp**, with the line "Ingen betaling kreves." The lines keep their minus signs. It has no account number, KID, forfallsdato, "Å betale" or QR code. The email that carries it is **Kreditnota fra <klubb>**, says nothing is to be paid, and has no payment details or pay link; the attachment is named `kreditnota-…`. In `Min side` it shows no due date or KID. Credit notes and fakturas share one number series, so a credit note gets the next free number (a credit note #289 is followed by faktura #290), and the PDF shows that number as **Nr.** under **Kreditnota**. An existing credit note keeps its stored PDF until **Regenerer PDF** is run on it.

#### Make a credit note from a faktura

Use this when a sent faktura asked for too much. Example: a member paid a summer faktura of 3 750 kr (one line, "Plassleie"), but the price was 3 000 kr, so the member paid 750 kr too much.

1. Open **Faktura → Sendt** and find the faktura. Click **Kreditnota** (the file-with-minus icon; on a phone or tablet the button is under the member's name). Brygge asks for a fresh TOTP.
2. Tick the line or lines to credit. For each line, type the amount to credit. You cannot type more than is left of the line, and all credit notes for the faktura together can never be more than the faktura's total.
3. Type the reason, for example "Feil pris på plassleie". The reason is printed on the credit note.
4. Leave **Send kreditnotaen på e-post til betaleren** ticked to email it to the payer.
5. Click **Lag kreditnota**.

Brygge then:

- gives the credit note the next number in the faktura series, dated today. Today's fiscal year must be open; if it is closed, Brygge refuses.
- prints **Krediterer faktura NN** next to the credit note date, so the payer sees which faktura it corrects. There is no MVA text.
- books it at once: debit the revenue accounts of the credited lines (for plassleie, 3120), credit 1500 Kundefordringer.
- for an **unpaid** faktura: deducts the credit from it. The member pays the rest. The KID and the pay link ask for the rest, and Brygge makes the faktura's PDF again with the deduction (the old one is archived), so a resend or reminder carries it.
- for a **paid** faktura: keeps the credit as owed to the member. The credit note shows **Tilgode 750 kr** in the list.

A credit note made this way is never unlinked or voided, and the faktura it credits cannot be voided. A wrong one is corrected with a new faktura. The faktura shows **Kreditert …** with the credit note numbers.

#### Deduct the credit from the member's next faktura

1. Open **Enkeltfaktura** and choose the member.
2. If the member has credit owed, the form shows **Medlemmet har kreditnota tilgode** under the total, with a ticked box per credit note: "Trekk fra kreditnota #N: 750 kr tilgode (fra faktura #M)". Untick it if you want to keep the credit for later.
3. Under the box you see **Fratrekk kreditnota #N** and **Å betale**. Make the faktura as usual.

The new faktura keeps its full price lines and books its full revenue (debit 1500, credit the revenue account). Its PDF lists the lines, then **Fratrekk kreditnota NN −750**, then **Å betale** with the rest. The KID payment, the pay link and online payment ask for the rest. Brygge books no entry for the deduction: the credit note already reduced 1500. The faktura counts as paid when the member pays the rest. If the credit covers the whole faktura, the PDF says nothing is to be paid, and the faktura counts as paid at once. If the credit is more than the new faktura, the rest stays owed for a later faktura. If you void the new faktura, its credit is free again.

#### Pay the credit back instead

1. Pay the amount from the bank to the member.
2. Book the outgoing bank row in **Tildel** to account 1500 (debit 1500, credit the bank).
3. On the credit note in **Faktura → Sendt**, click **Betalt tilbake** under the **Tilgode** chip. Brygge asks for a fresh TOTP and then asks you to confirm the amount.

Brygge books nothing for step 3. It closes the rest of the credit, so it is never deducted from a faktura again, and keeps when and by whom. The credit note then shows **Betalt tilbake 750 kr**.

Only a credit note made with **Kreditnota** from a paid faktura is credit owed to the member. A credit note you linked by hand to a paid faktura (**Motregn mot faktura**) is never offered in **Enkeltfaktura**.

#### Link a credit note to a faktura

A credit note only settles the faktura it cancels once you link them. A credit note made from a faktura (above) is linked already; this is for imported credit notes and older ones:

1. Click **Motregn mot faktura** (the scales icon) on the credit note. Brygge asks for a fresh TOTP.
2. Pick the faktura from the list. Only fakturas with the same payer and the same amount are offered, and not ones already credited. If the one you want isn't there, pick **Søk etter en annen faktura …** at the bottom of the list.
3. The result depends on that faktura:
   - **Open** → both count as settled (**Motregnet mot #N**), and the faktura reads **Kreditert av #M**.
   - **Already paid** → the member has the amount owed back (**Tilgode medlem**). Refund it or carry it forward.

#### Credit notes without a member, or for another payer

Some imported credit notes have no member, so no faktura matches the payer and the list is empty. Brygge then opens a search instead: type the faktura number or the payer's name and click **Motregn** on the right faktura. The search shows the club's open and paid fakturas that aren't voided or already credited, newest first, with the amount, date and payer. It shows at most 25; if there are more, it says so, and you narrow the search by number or name. Matching by amount alone isn't enough (many imported fakturas share an amount), so check the number or payer before you pick.

- A faktura with a different amount is marked **Annet beløp** and can't be picked: a link always credits the whole faktura. To credit part of a faktura, make the credit note from the faktura (see [Make a credit note from a faktura](#make-a-credit-note-from-a-faktura)).
- If the credit note has a member and the faktura is for someone else, it is marked **Annen betaler**. Brygge asks "Kreditnotaen og fakturaen har ulik betaler" before linking them. A credit note without a member needs no such confirmation.

The audit log records that the faktura was picked by hand and whether the payers differed. **Angre motregning** undoes a wrong pick.

Nothing new is booked in the accounts. A booked credit note already cancels its faktura's receivable, and imported history isn't booked at all. Brygge refuses links it can't make safely: a partial credit (make the credit note from the faktura instead), a faktura that credit notes already credit in part, a faktura that has credit deducted from it, different payers you haven't confirmed, or one side booked and the other not. The one exception is a Brygge credit note for an imported faktura: it can be linked once the opening balance carries that faktura (see [Payments for fakturas from the previous system](#payments-for-fakturas-from-the-previous-system)); before that it is refused as a booking mismatch (one side booked and the other not); the missing booking is the opening balance. **Angre motregning** (the undo icon) reopens the faktura. A linked credit note can't be voided until you undo the link.

## Kortbetaling: refusjon og innsigelser

A card payment (Stripe) can be paid back from Brygge, and a member's bank can also dispute one. Both show on the payment and the faktura, and both end in the accounts without you booking anything by hand. Only the treasurer and admin can refund, and Brygge asks for a fresh TOTP first.

### Refunding a card payment

The **Refunder** button is on the payment in `Admin → Betalinger` and on the faktura row in the **Sent** list. It shows only for a card payment that still has money left and no open dispute. It opens a dialog:

1. **Which payment.** Normally one. When the member paid the same faktura twice, the second payment is marked **dobbeltbetaling** and preselected (see [Paid twice](#paid-twice-dobbeltbetaling)).
2. **Amount.** Prefilled with everything that is left. Type a smaller amount for a partial refund.
3. **Reason.** Required. It is kept on the refund for the audit trail and is never shown to the member.
4. **Krediter or Krev inn på nytt**, only when you refund all of a faktura's payment (below).

The money is back on the card in 5–10 days. Brygge books nothing when you click: the refund is booked, with its credit note, once Stripe reports it (see [What Brygge does with a refund](#what-brygge-does-with-a-refund) for when). Until then the payment shows the refund but the faktura looks unchanged.

A refund made in the Stripe Dashboard instead is picked up the same way, and a refund of the whole payment is credited automatically. You don't need the button for it.

### What Brygge does with a refund

Every refund of a sale issues a **credit note** (kreditnota) for the refunded amount, to the same payer as the faktura, dated the day the refund was booked. It is booked in the accounts and emailed to the payer (the PDF only, when the payer has no email address). The PDF says "Beløpet refunderes til kortet som ble brukt ved betalingen" and asks for no payment (see [Credit notes](#credit-notes-kreditnotaer)). A credit note made by a refund is never voided: a correction is a new document.

- **Partial refund.** The faktura stays paid and gets the chip **Delvis refundert 90 kr**. Its credit notes are listed under the chip (**Kreditnota #N**, click for the PDF). Several partial refunds each make a credit note; when they add up to the whole faktura it counts as fully refunded.
- **Full refund.** The chip reads **Refundert** and the faktura counts as credited: it is settled, never past due and never reminded. The payment in `Betalinger` stays in the list with the same chip, so you can see where the money went.
- A refund's credit note reads **Kreditnota for refusjon av #N** in the list. It is never **Tilgode medlem**: the money went back to the card, so the club owes nothing and you can't link or void it by hand.

**When.** With **Bokfør og avstem automatisk** on, a card refund and its credit note are booked, and the credit note emailed, within minutes of Stripe reporting the refund, whether you made it in Brygge or in the Stripe Dashboard. The same goes for card payments, disputes and Stripe payouts. With it off, they are booked at the next **Synk Stripe**, **Synkroniser** or bank upload.

### Krediter or Krev inn på nytt

When you refund all of a faktura's payment you choose what the faktura becomes:

| | Credit note | The faktura |
|---|---|---|
| **Krediter** (default) | yes, for the full amount | credited, closed |
| **Krev inn på nytt** | none | open again, as if never paid: reminders, a new pay link and bank KID matching all work |

**Krev inn på nytt** is hidden once part of the payment was refunded, because those credit notes already stand. Use it when the money came back for a reason on the card side and the member still owes the faktura.

### Ny faktura

After **Krediter**, the club often still wants the money (a wrong card, a payment the member changed their mind about). The credited faktura has a **Ny faktura** button. It asks for a fresh TOTP and a confirmation, then issues a new faktura:

- the same lines as the credited faktura (quantity and price kept), with any role exemption folded into the line it reduced, so it bills what the member actually paid; an exemption that belongs to no line is left out;
- the same payer, at the member's current name and email (an organisation's own invoice address is kept);
- issued today and due in 21 days, numbered like any faktura, booked and emailed like one you create by hand (to a payer with no email address it waits in **Utkast**).

It can be done once per credited faktura: the old row then reads **Ny faktura #N** and the new one **Erstatter #M**. If you delete that new faktura (while it is a draft) or void it, **Ny faktura** is offered again. The credit notes stay. If the refund later fails, Brygge does not bill again for the money that came back, since the new faktura already collects it: the failed refund waits in Tildel (**Mislykket refusjon – fakturaen er utstedt på nytt**) for you to assign it to an account or dismiss it. **Ny faktura** is not offered after a partial refund, after **Krev inn på nytt** (the faktura is open already), or for a refund that failed and was re-billed automatically.

### When a refund fails

If Stripe reports that a refund could not be paid out, the money stays with the club. Brygge keeps the credit note, which is never voided, and issues a new faktura for the same amount to the same payer, settled by the money that came back at once. The new faktura is already paid, so nobody is asked to pay it: it is never overdue, never reminded and has no pay link. Its PDF is headed **Faktura** and shows the number and date, but instead of the account number, KID, forfallsdato, "Å betale" and QR code it shows **Status: Betalt** and the line "Ingen betaling kreves. Fakturaen er allerede betalt." The email that carries it (**Ny faktura fra <klubb>**) says the same, and resending that faktura by hand (it is issued already sent) gives the same email, never the usual one with a KID and a pay link. Other fakturas are not affected: even a paid faktura printed again keeps its payment details.

### Disputes (innsigelser)

When a cardholder disputes a payment with their bank, the bank takes the money back from the club's Stripe balance until the dispute is decided.

- The payment shows the red chip **Omstridt** (hover for the deadline) to the treasurer and admin; the harbor master and board do not see disputes, since they name a member who charged back. The club's treasurer address gets an email with the amount, the faktura and the deadline, and a link to the dispute in Stripe.
- `Betalinger` shows **Omstridte kortbetalinger som venter på svar** at the top while any wait, with a link to Stripe's list sorted by deadline (treasurer and admin only).
- **You answer in the Stripe Dashboard**, before the deadline: evidence is given there, not in Brygge. The chips link straight to the dispute.
- While a dispute is open the payment can't be refunded.
- In the accounts the withdrawn amount and Stripe's dispute fee are booked as a loss (account 7830 *Tap på fordringer* by default) and reversed if the club wins. The faktura stays paid. When it is decided the chip becomes **Tvist tapt** or **Tvist vunnet**. Whether to invoice again after a lost dispute is a board decision; Brygge never does it on its own.

### Paid twice (dobbeltbetaling)

A member who pays the same faktura twice by card (two browser tabs, say) has the second payment held in Tildel as a card payment that settles nothing. Refund it from `Betalinger` (the dialog preselects it): Brygge then books the payment and its refund together, with no credit note and no change to the faktura, which stays paid by the first payment. A partial refund of a duplicate is left in Tildel for you to decide.

### What the member sees

In `Min side → Fakturaer` a fully refunded faktura reads **Refundert**, with the line "Hele beløpet er betalt tilbake til kortet ditt" and links to the credit notes. A partly refunded one stays **Betalt**, with "Delvis refundert: 90 kr er betalt tilbake til kortet ditt". The credit note itself reads **Kreditnota – refusjon**. Members don't see the reason, the Stripe links or any dispute.

If a refund made in Stripe doesn't show up in Brygge, run **Synk Stripe** in Tildel; a refund Brygge can't place yet is listed there with the reason.

## PDF archive

Every regenerate inserts the prior PDF bytes into `invoice_pdf_archive` inside the same transaction as the overwrite, so a failure mid-flight leaves the original PDF in place. Two ways to access an archived version:

1. **From the FakturaList row** — click the history (clock) icon next to the PDF download icon. Opens a popover with every archived version.
2. **From the Archive tab in `Admin → Faktura`** — search by invoice number. Shows the current PDF link plus every archived version. Use this when you only know the invoice number (e.g. a member dispute).

The audit log records every regenerate with the `prior_pdf_bytes` field so the trail confirms what was preserved.

## Did the faktura reach the member?

Open **Leveringslogg** (the envelope-with-magnifier icon in the row's actions on the Sent tab; it asks for your authenticator code). It lists every time Brygge emailed the faktura — the first send, each resend and each reminder — with what happened to it. On the Sent tab, a faktura whose latest email needs a look (rejected, blocked, not sent, outcome unknown, delayed, marked as spam) also carries a small coloured badge under the member's email address.

Since the club sends faktura mail through Amazon SES, each send carries the delivery report SES received back:

| Status | Meaning | What to do |
|---|---|---|
| Accepted by recipient's server | The member's mail server took the mail. Whether it then went to the inbox or to spam can't be seen from the club's side. | Nothing. If the member can't find it, ask them to check spam. |
| Handed to the mail service | SES has the mail; its delivery report usually arrives within minutes. | Check again shortly. |
| Queued, no answer yet | SES has started delivering, no answer from the member's server yet. | Check again in a few minutes. |
| Delayed, will retry | The member's server asked to try later. SES retries on its own. | Wait and check again later. |
| Gave up after retries | The member's server kept asking to try later until the mail service (SES, or the club's mail server) gave up. | Check the address and resend later. |
| Rejected | The member's server refused it (for example no such mailbox), or SES refused the message. | Check the address, correct it, and resend. If it was a hard bounce of a correct address, see *Blocked* below. |
| Blocked: on the suppression list | SES did not send the mail at all: the address bounced hard before (or the member reported spam), so it is on the club's suppression list. | See below. |
| Marked as spam | The member clicked "this is spam" on the mail. SES puts the address on the suppression list. | Do **not** resend and do **not** remove the block. Contact the member another way. |
| Not sent | The mail service refused the message before taking it. Nothing went out. | Resend. |
| Outcome unknown | The connection broke while the mail was being handed over; it may or may not have gone out. | Ask the member before resending, so they don't get it twice. |
| Sending | Brygge is handing the mail over right now. If it stays like this, the send was interrupted. | Treat as *Outcome unknown* after a few minutes. |

Each send lists the events behind its status (accepted by SES, delivered, bounced with its type, the member's server and its answer) so a technical reader can see exactly what happened. A send that went to a different address than the faktura's current one shows that address.

### Blocked sends and "Remove from suppression list"

SES keeps one suppression list for the club. After a hard bounce (the member's server said the mailbox does not exist) or a spam complaint, SES adds the address and refuses every later mail to it, so a wrong or dead address does not damage the club's sending reputation ([how the list works](https://docs.aws.amazon.com/ses/latest/dg/sending-email-suppression-list.html)).

A blocked send, and a send that hard-bounced, shows **Fjern fra blokkeringsliste** (Remove from suppression list). It asks for your authenticator code, then for confirmation, and then removes the address from the list. It does not resend: resend the faktura afterwards.

Use it when the address is correct and the bounce will not repeat:

- the member's mailbox was full or disabled and has been fixed;
- the bounce was caused by a fault on the club's side (for example a mail that was malformed);
- the member's provider had a temporary fault that it reported as permanent.

Do **not** use it:

- after **Marked as spam**: the member asked not to get the mail, and sending again risks the club's account. Brygge does not offer the button for any send to an address that was marked as spam, and refuses the removal if Amazon SES says the address is blocked because of a spam report;
- when the address itself is wrong: correct the address on the member or the faktura instead, then resend;
- repeatedly for the same address: if it bounces again it goes straight back on the list, and every hard bounce counts against the club with SES.

### Sends through the club's mail server

While the club sends app mail through its own mail server instead of Amazon SES, Brygge reads that server's log every few minutes and records the outcome on each send. The badge on the Sent tab then works the same way: a faktura whose latest email was **Delayed, will retry**, **Rejected** or **Gave up after retries** shows it, usually within 5–10 minutes of the answer from the member's server. A **Rejected** send also gives the member an **E-post avvist** badge on the Members page (see [members.md](members.md#email-rejected-badge)). A **Rejected** send that the member's server later accepts on a retry turns into **Accepted** on its own. These sends never show *Blocked* or *Marked as spam*: only SES reports those.

### Sends from before Amazon SES

Sends from before the switch are matched against the club mail server's own log, which covers about the last month, and can show these statuses as well:

| Status | Meaning | What to do |
|---|---|---|
| No delivery record | Brygge recorded the send, but the club's mail server has no trace of it ten minutes later. The mail probably never left. | Resend, and report it — this is how earlier mail faults looked. |
| Just sent | Sent in the last ten minutes; the log may not show it yet. | Check again shortly. |
| Older than the mail log | The mail server's log covers about the last month. | — |
| Log unavailable | This server can't read the mail server's log (or the read failed). | Report it. |

The mail server's log names the address and the time, not the faktura, so each of these sends is matched to the mail handed over within three minutes of it, to the faktura's current address. Two fakturas mailed to the same member in the same minute can therefore show each other's record, and sends made before the address was changed show as **No delivery record**. These older sends disappear from the log about a month after the switch.

## What can go wrong — and how to spot it

### "Email server returned 502 during bulk send"

The mail server briefly rejected the message. The faktura **stays as draft** (no `sent_at` stamp) — so no risk of double-sending. Just retry the bulk send for whichever drafts remain.

### "Status chip shows Draft but the member says they received the faktura"

A rare race where the email went out but the post-send DB stamp failed. Reconciliation:

```bash
# On the mail server, list submissions to the member in the time window
ssh root@<domain> -- \
  'journalctl -u stalwart.service --since "today 10:00" --no-pager -o json \
     "MESSAGE=Queued message submission for delivery" \
   | jq -r "select((.TO // \"\") | test(\"member@example.org\"; \"i\")) | [(.__REALTIME_TIMESTAMP|tonumber/1000000|floor|todate), .QUEUEID] | @tsv"'
```

If a submission to the member's address shows up but the faktura is still in Drafts, manually stamp it:

```sql
UPDATE invoices SET sent_at = now() WHERE id = '<invoice-id>';
```

Do **not** click "Send" again — that would double-deliver.

### "Membership column is empty even though I sent a faktura"

The chip is keyed on `price_items.category IN ('membership', 'harbor_membership')`. Annual dues should use `membership`; the one-time harbor-equity payment uses `harbor_membership`. If your membership fee is set up under a different category, the chip won't pick it up — edit the price item's category to `membership` and the chip will appear on the next reload.

### "Slip rental chip is empty for a member who got a plassleie line"

Same thing — `slip_fee` is the recognised category. Edit the tiered price items to use `slip_fee` and the chip will appear.

## Single faktura — for ad-hoc bills

For one-off bills (a guest-slip fee, a non-member service), use **Faktura → Opprett → Enkeltfaktura** instead of bulk. The dialog **Opprett faktura** has:

- **Mottaker** — choose **Privat** or **Organisasjon**. For a person, search for a member, or type a name and **Adresse** for someone who is not a member. For an organisation, type the **Organisasjonsnavn**; Brygge searches Brønnøysund and fills in **Organisasjonsnummer** and **Organisasjonsadresse**. It warns you when the organisation is bankrupt, deleted or winding down. Add **Kontaktperson (Att:)**, **Deres ref.** and **Faktura-epost (valgfri)** as needed.
- **Regnskapsår** and **Forfallsdato**.
- **Linjer** — add lines **Fra prisliste**, or a **Tilpasset linje** with your own text. Each line needs a description, **Antall** of 1 or more, a positive **Enhetspris** and an account. Tiered lines (slip rent by beam) need a member and a boat.

Click **Opprett faktura**. Single fakturas go through the same draft → send → paid flow.

## Reconciliation tips

- **End of year:** run `Admin → Accounting` to view the income summary for the period. The faktura-status donut and headline cards (Fakturert / Motteke / Utestående / Forfalle) show counts beside amounts. Compare against bank statements. Voided fakturas don't appear in the income totals.
- **Recurring members who never pay:** Sent tab → filter `Past due` chip → bulk **Send purring** to nudge.
- **Closing the period:** once everything is reconciled, mark the fiscal period as closed in `Admin → Accounting`. After that, no new fakturas can be issued against that period — protects historical balance sheets. Closing is refused while the period still has **draft** (kladd) bilag, and the message lists them per source. Post them, or delete an abandoned draft with the bin icon on the Bilag page. Drafts that came from a bank row are undone with **Angre bilag** on the Bilag page ([Undo a booked bank row](#undo-a-booked-bank-row-angre-bilag)); drafts from a Vipps row from **Tildel**.

  **A year kept in the previous system.** If the club moved to Brygge from another system, the years before the cutover are booked there, not in Brygge. Mark such a year as a reference year (`Admin → Regnskap → Bilag`): it then takes only cost bookings, which momskompensasjon needs, and **Bokfør Vipps-utkast** is not offered for it, since that income is already in the previous system's accounts. See [Moving from a previous system](migrating-from-previous-system.md#the-year-before-the-cutover).

  **Vipps drafts from before automatic posting.** Vipps bilag created before posting became automatic are still drafts. On the Bilag page, pick the year and click **Bokfør Vipps-utkast**. A preview shows:
  - how many drafts will be posted as they are, with totals per account;
  - which parked payments will be rebooked, and where to: an account, or the faktura they pay. These are payments sitting on 3900 Andre inntekter, or on 1500 Kundefordringer with no faktura.
  - which drafts are left alone, and why: unbalanced, linked to no row, already booked elsewhere, or a 1500 payment with no faktura that no rule can place.

  Each proposed rebooking has a tick box, ticked to begin with. Untick the ones you don't agree with: they are left exactly as they are (not rebooked, and not posted on 3900 or 1500 either) and are offered again the next time you run it. A settlement's fee and payout drafts are posted only when every payment in the settlement is posted. The preview counts every proposed rebooking as done, so if you untick one, the settlement it belongs to keeps its fee and payout as drafts until that payment is booked. Brygge checks each ticked one again when you confirm; one that no longer fits, or would now go somewhere else than the preview showed (say, a faktura was issued in between), is skipped and left as it is.

  Rebooking uses the same rules as automatic Vipps assignment. Turn that on first under `Økonomiinnstillinger → Vipps` (with the tie category). Otherwise the 3900 payments are posted there unclassified, and the 1500 payments with no faktura are left alone. Running it again does nothing new.

  **Vipps payments already posted on 3900.** Before automatic Vipps booking, unmatched payments were parked on 3900 Andre inntekter and posted there by **Bokfør Vipps-utkast**. Those are already in the books, so the draft rebooking above cannot reach them. On the Bilag page, click **Reklassifiser Vipps-inntekter på 3900** to move them:
  - It looks at every posted Vipps payment on 3900 in an **open** year, whatever year you have selected. A preview lists each one with its date, amount, where it is now and where it would go (the account and the price item), or why it stays. Totals per account are shown above the list.
  - A payment moves only when its amount fits one price item (or one category) the same way automatic booking would decide. It is booked as a normal Vipps payment on that income account: Brygge reverses the old bilag and posts a new one with the same date. The old bilag stays in the books as reversed, and the new one's text names it. The Vipps payout, the fee and the bank deposit are not touched, so a settlement that is already cleared stays cleared, and the income only moves from 3900 to the new account.
  - Click **Reklassifiser N** and confirm. This needs a fresh TOTP code, asked when you click. Brygge checks every payment again when you confirm and moves only what the preview showed; one that changed in the meantime is skipped. The result lists what moved, with the new bilag number.
  - **Må tildeles faktura N:** the payer has one open faktura for exactly this amount, so the payment probably paid it. It is not moved. Undo its booking with **Angre** and assign it to the faktura in **Tildel**.
  - **Stays on 3900:** an amount that fits no price item, or several categories, or only as several nights, or a members-only price for a payer Brygge does not know; a payment where a faktura is marked paid for the same amount with no booking to explain it (it may be this payment, so check the faktura first); and anything with a different bilag shape (booked together with a bank row, tied to a faktura or a web shop order). The reason is shown on each line.
  - Payments on 3900 in a **closed** year are only counted ("ligger i lukkede perioder"). Reopen the year to move them.
  - It is refused when **Bokfør entydige Vipps-betalinger automatisk** is off, because the same setting and tie category decide the price item. Running it again does nothing new.

  **Payments on 1500 with no faktura.** An early Vipps import booked some payments to 1500 as if they paid a faktura, without saying which one. Before rebooking one, Brygge checks whether it may have paid a faktura after all. It may have if a faktura is marked paid for the same amount (within 1 kr) and no bank or Vipps booking on that faktura explains the payment, and either:
  - the faktura is the same payer's, or its KID is in the Vipps message; or
  - the faktura was marked paid within 7 days of the Vipps payment, whoever it belongs to (people often pay a partner's faktura).

  Then:
  - **It may have paid a faktura:** it is left alone, and the reason names the faktura. It can't be released either. There is no way to sort this out in Brygge yet: the draft stays until the faktura link is resolved (BRY-397). Contact the developer in the meantime.
  - **It paid nothing, and a rule places it:** it is rebooked to the price item's account, or assigned to the payer's single open faktura of that amount.
  - **It paid nothing, but no rule places it** (or automatic assignment is off): it is left alone and gets a **Frigi** button under the preview. This includes an amount that only fits a price as several nights (2,700 kr = 9 × 300 kr): it is never rebooked automatically, so use Frigi and assign it in Tildel. Frigi deletes the draft and puts the payment back in the Vipps queue, where you assign it by hand in Tildel. Frigi asks for a fresh 2FA code, and is refused once the year is locked or closed.

### Bank statement → invoice reconciliation

When you upload a bank statement (`Admin → Accounting → Bank & Vipps`), the KID auto-matcher links each incoming row to the corresponding invoice and back-links `invoices.payment_id` so the faktura-status widgets update. After deploying improvements to the matcher, click **Synk Vipps** (Vipps drafts) or **Synk bank** (KID matches) to retroactively re-run the cascade over already-imported rows.

**Synk bank** also marks a faktura paid when an earlier booking already paid it but the faktura wasn't marked. It trusts only a bank row whose booking is posted and credits 1500 Kundefordringer, and whose KID is the faktura's own (a row without a KID, or one already assigned to another faktura, is never used). A row booked to another account, or a draft or voided booking, doesn't count. Imported fakturas have no KID, so this never marks one paid.

### Payments for fakturas from the previous system

A faktura imported from the previous system (the **Importert** tab) was never booked in Brygge. When a member pays it, booking the payment would reduce the amount owed to the club (1500 Kundefordringer) by money Brygge never recorded as owed, so the accounts would show a debt the club doesn't have. Brygge therefore books such a payment only once that faktura's amount owed is in Brygge's accounts, which happens when the **opening balance** (inngående balanse) from the previous system is posted. The opening balance must be dated on or after the faktura and on or before the payment.

Until then:

- In **Tildel**, assigning the payment to the imported faktura (bank or Vipps, one row or several) is refused with a message saying the opening balance is missing. Nothing is booked, and the payment stays in Tildel. Assign it again once the opening balance is posted.
- The KID and name matching never books it either; it stays in Tildel.
- The member still sees the faktura on their payables page, but without a pay button; they can pay by bank transfer. **Copy pay link** on such a faktura says the same as Tildel.

Payments dated before the opening balance (for example in the previous year) stay refused even after it is posted, because the opening balance didn't exist yet when they were paid. Those payments belong to the previous system's books; whether they settled a faktura shows in its open-items list.

The opening balance is dated on the cutover (the first day of the club's first year in Brygge) and is posted as part of the move from the previous system. Brygge has no button for it yet. The whole workflow is in [Moving from a previous system](migrating-from-previous-system.md).

### Automatic booking of bank payments without a KID

Some members pay by plain transfer, without the KID. Turn on **Bokfør entydige bankinnbetalinger uten KID automatisk** under **Admin → Økonomiinnstillinger → Bankinnbetalinger uten KID** to have Brygge book such a payment by itself after each bank upload and **Synk bank**, but only when the match is clear:

- the payer's name (the "Fra:" name, or the bank's sender) matches exactly one member, or a name you taught (in Tildel with **Hugs betalaren**, see below, or in the Vipps queue);
- that member has exactly one open faktura dated on or before the payment, with nothing paid on it yet;
- the amount is the faktura total to the øre.

It never books a payment that mentions a KID or a faktura number (the normal matching handles those), a payment from the club's own accounts, two payments for the same faktura, a row that seems to belong with another row (**Mogleg par**), an imported faktura from the old system, or a payment in a closed year. Everything else stays in **Tildel**.

The upload and **Synk bank** results list what was booked, and each line has **Angre**, which puts the payment back in Tildel and reopens the faktura. Once you have undone a booking, Brygge never books that payment by itself again: it waits in Tildel until you book it yourself, and the results count it as undone by a person. This goes for every booking Brygge makes by itself (KID payments, transfers between the club's accounts, Vipps payouts too). The setting is separate from the Vipps one and is off until you turn it on. Until then, Brygge keeps using its older rule that books a payment whose sender has the same full name as one member with one open faktura of that amount.

### Automatic booking of bank fees

The bank takes a small fee each month, for example **Transgebyr Nettbank Bedrift**. In **Tildel**, a row whose text mentions "gebyr" suggests account 7700 Bankgebyrer. Brygge can also book these rows by itself. Under **Admin → Økonomiinnstillinger → Bankgebyr**, tick **Bokfør bankgebyr automatisk på 7700 Bankgebyrer** and save. It is off until you turn it on. Ask your revisor first: the bank statement row is the only documentation (bilag) for the fee.

With **Automatisk bokføring** on, the run at every start and every night books a bank row to 7700 (debit 7700, credit the bank account) only when all of these are true:

- money goes out of the account;
- the row has no recipient account, so the money stays with the bank;
- the text matches the pattern in **Tekst i bankutskriften** (a regular expression; the default `^Transgebyr` means "starts with Transgebyr", the text SpareBank 1 uses). If your bank writes another text, change the pattern before you turn the rule on;
- the amount is at most **Høyeste beløp** (default 200 kr, at most 1000 kr).

Everything else stays in **Tildel**: a larger amount, a row with a recipient account, other text, a row in a year that is not open, and a row that seems to belong with another row (**Mogleg par**). Each booking can be undone with **Angre bilag** on the **Bilag** page. Once you undo it, Brygge does not book that row by itself again.

### Teaching Brygge who a payer is (Hugs betalaren)

A member's payment often comes from someone else's account: a spouse, or the member's company. Brygge can't match that sender's name to the member by itself. When you assign such a payment to the member's faktura in **Tildel**, the box **Hugs betalaren** above the suggested fakturas (and in the dialog for several rows) remembers the sender for that member. The next payment from the same sender is then matched to the member automatically, by both the bank and the Vipps automatic booking.

- The box is ticked by default. Untick it when the sender paid for the member just this once.
- It is hidden when there is nothing to learn: the sender already is the member (by name or an earlier alias), the payment comes from the club's own account, or the row has no sender name. For several rows it shows only when all the rows have the same sender.
- When the sender's name is already another member's name, or remembered for another member, the box starts unticked with the warning **Namnet høyrer alt til eit anna medlem**. Ticking it anyway moves the name to this member, so that member's own payments would no longer be matched to them. Do that only when you are sure.
- To undo, go to **Admin → Økonomi → Vipps-kø** and delete the name under **Lærte alias**. Teaching and removing a name both ask for a fresh two-factor code.

### Export bank statements up to yesterday

A transfer still under way when you export a statement appears as a bare **Overførsel**, with no sender and no reference text, dated on the export day. The settled row (for a Vipps payout, **Utb. … Vippsnr …**) only appears in a later export. So:

- Export up to **yesterday**. If the statement does run to today, the upload result warns you; upload that day again once it has settled.
- When a later statement brings the settled row, Brygge updates the provisional row with the settled text (and date, if the bank booked it a day or two later), or dismisses it as **Erstattet av oppgjort rad**. The upload result shows how many. The Vipps payout then clears on the next **Synkroniser**.
- If the settled row has the same reference but another amount, or a date more than two days later, nothing is changed and the upload result lists it. Look at it in **Tildel**.
- If an upload stops partway, upload the same file again. Rows already stored are skipped.
- In **Tildel**, such rows carry a **Foreløpig** badge. Don't book them by hand; upload the day again instead.

### Finding the right account in Lag bilag

**Lag bilag** in Tildel books a row or a Vipps payment to an account instead of a faktura. Under each account the picker shows, in grey, the price categories and price items that book to it by default, for example `3300 — Salgs- og tjenesteinntekter` with *Tenester · Slipping liten båt, Slipping stor båt*. The search box searches those too: typing **slipping** finds the account slipping is booked to, whatever the account is called. Case and æ/ø/å don't matter, and every word you type must match.

When the amount fits a price item exactly (or a whole number of nights, days or hours of one), its account comes first under **Foreslåtte** with *Beløpet passar prisartikkel: …*. It is **Sannsynleg** when every fitting price item books to that account and one of them fits as a single price (one night, one season), and **Svak** when they spread over several or the amount fits only as several nights ("9x Bobilplass per døgn"): such an amount may as well be a price no item lists. Members-only prices are suggested only when the payer is recognised as a member. Nothing is picked for you: press **Tildel** on the account you want.

**Tildel** on an account does not post. It opens **Kontroller bilaget** (BRY-763): the account, the description, the net, and every row that the bilag links (for a pair booked together, both rows). Several ticked rows that are not one group get one bilag each, and the step says so. You can choose a faktura PDF or a receipt image (PDF, JPEG, PNG, WebP or HEIC, at most 10 MB). **Bekreft** posts and then attaches the file to each new bilag. **Tilbake** returns to the account list; closing the dialog posts nothing. The same step applies to a Vipps payment booked with **Lag bilag**.

**Supplier sections.** An outgoing row paid to a registered supplier's account number, or whose recipient name has the supplier's name match, is listed in a section for that supplier above the other rows (BRY-762). The header shows the name, the row count and the sum; click it to open the section, or **Velg alle** to tick its rows. **Lag bilag** on such rows suggests the supplier's cost account first. Set the account numbers and the name match under **Leverandører** on the **Inngående fakturaer** tab; see [Group the supplier's payments in Tildel](supplier-invoices.md#group-the-suppliers-payments-in-tildel).

Price items have no account of their own: the account comes from the item's category. A faktura line can still be booked to another account when the faktura is made.

**Renaming an account.** Clubs created before October 2026 have 3300 named *Salgsinntekter*; new clubs get *Salgs- og tjenesteinntekter*. Rename it in `Admin → Accounting → Kontoplan` (`/admin/accounting/accounts`): click the row, change the name or description, and save. This works for the standard (system) accounts too. Their MVA status is locked, and the account number, type and deletion stay as they are. Bookings and reports follow the account number, so renaming changes nothing already booked.

### Undo a booked bank row (Angre bilag)

A booked row leaves **Tildel**. To undo its booking, open the bilag on the **Bilag** page (**Admin → Accounting → Journal entries**) and click **Angre bilag**: the undo icon in the row, or the button when you open the bilag. You need the treasurer or admin role, and Brygge asks for your authenticator code first. **Annuller** is not offered on such a bilag: it is linked to a bank row, so only **Angre bilag** releases what it booked.

The dialog lists what will happen, before anything changes:

- each bilag, with its number, date and amount, gets a reversing bilag in the same year. The original stays in the books, marked annullert. A draft bilag is deleted instead;
- each bank row goes back to **Tildel**;
- each faktura the row paid is unpaid again;
- each supplier invoice linked to the bilag can be matched again on **Inngående fakturaer**. Its PDF stays.

Click **Angre bilaget** to confirm. Then book the row again in **Tildel**. Brygge's automatic booking leaves the row alone from now on, so it does not book it the same way again.

**A refund pair is undone as one.** A refund pair is two rows: a payment that came in and the refund that went out, booked as two bilag. **Angre bilag** on either reverses both. The outgoing row goes back to **Tildel**. The incoming row keeps its reason (for example **Dobbeltbetaling**) and waits under **Refusjoner** again for its real refund.

The dialog says why instead, and nothing changes, when:

- the bilag is in a closed year. Correct it with a new bilag in an open year;
- the bilag is in a reference year and is not a cost;
- a power billing round counts the payment as power cost. Remove the row from the draft round under **Strøm** first; a round that is issued cannot change, so correct with a new bilag;
- the bilag also books a card payment or refund. Undo that from the Stripe row;
- a faktura it paid has a credit note or a card refund. Correct with a new bilag;
- a faktura it paid is a membership application (innmelding), whose payment made the person a member. Correct with a new bilag.

A payment back of credit (**Betalt tilbake**) is not linked to its bank row: undoing that row's bilag does not reopen the credit.

### Rows that belong together (Mogleg par)

Some bank rows only make sense together: a harbour-share buy-back paid out and the overpayment the recipient sent back, or a payment and its refund. Booked one at a time, the return would land as income. Tildel marks such rows **Mogleg par** when they go opposite ways on the same bank account within 60 days and share the other party's account number or name, or reverse each other exactly within 14 days. **Sjå mogleg par** is a weaker hint: the two rows only net to a price item's amount.

- **Lag bilag** on such a row asks **Høyrer denne rada saman med ei anna?** For a **Mogleg par** you must choose before you can assign: **Bokfør saman** with the suggested row, or **Nei, bokfør berre denne rada**.
- **Bokfør saman** makes one bilag for the net (e.g. −63 000 and +1 000 → −62 000), with one bank line and the net on the account you pick. Any account except a bank account or Kundefordringer (1500) can be picked, so a buy-back can go to a balance account rather than revenue.
- Selecting both rows and pressing **Lag bilag** does the same. A selection that leaves a likely partner out asks you to confirm that the rows should be booked separately.
- **Lag bilag** books the ticked rows only when you press it on one of them, or in the selection bar. Pressed on a row outside the selection, it books that row alone.
- **Angre** on either row unbooks both.
- The two rows must be on the same bank account and in the same fiscal year, and must not net to zero (that is a transfer between the club's own accounts: use **Synk bank** or **Par som overføring**, below).

### Transfers between the club's own accounts

**Synk bank** pairs a transfer between two of the club's bank accounts by itself (the row going out of one account and the row coming into the other, same day and amount) and books one bilag for both, as a draft. If you press **Angre** on such a transfer, both rows go back to **Tildel** and **Synk bank** no longer pairs them: an undo is final for the automatic booking. To pair them again, or to book a transfer **Synk bank** did not pair (the two rows are dated a few days apart, or the statement has no account numbers):

1. In **Tildel**, clear the filters (a direction filter hides one side of the transfer) and tick the two rows: the one going out and the one coming in.
2. Press **Par som overføring**. You are asked to confirm your identity, then to confirm the transfer: the amount, the account it goes from, the account it goes into and the date.

Brygge then books one bilag, debit the account the money went into and credit the account it came from, and **posts it at once**: it is your booking, not a draft. The button only appears when the two rows can be a transfer, and Brygge checks again when you confirm:

- the rows are on two different bank accounts of the club;
- one goes out and the other comes in, for exactly the same amount;
- they are at most 14 days apart and in the same fiscal year. The bilag is dated on the later of the two dates. A pair dated 31 December and 2 January cannot be booked as one transfer; and while Tildel is filtered by year you cannot select both rows of such a pair either;
- the fiscal year is open. A year that does not exist yet is created, as when you book a row with **Lag bilag**; a closed or locked year is refused;
- neither row is booked, dismissed (a dismissed row cannot be paired as a transfer), paired as a refund, an in-flight row from a statement exported on the day of the transfer (export the statement again), or a Vipps or Stripe payout. An incoming payment carrying the KID of one of the club's fakturas is a faktura payment, not a transfer: assign it to the faktura. The button is not shown for an incoming row with a KID, or for two rows in different years.

**Angre** on either row undoes the transfer: the bilag is voided, both rows go back to **Tildel**, and **Synk bank** leaves them alone again until you pair them.

Transfers you booked earlier with a **Nytt bilag** and dismissed in Tildel as **Intern overføring** stay as they are: Brygge never pairs dismissed rows again, by **Synk bank**, by automatic booking or with **Par som overføring**.

The transfer bilag **Synk bank** makes is a **draft**: post it on the **Bilag** page. Until it is posted it counts nowhere, and a year that still holds drafts cannot be closed. When the club has [automatic booking](#automatisk-bokføring) on, Brygge also pairs transfers by itself at every start and every night, as **Automatisk bokføring**. Those bilag are drafts too and wait for you to post them.

Make only one bilag for the pair; don't also make a **Nytt bilag** per row, and don't book each row on its own to the other bank account: either books the transfer twice.

Changing which bank account a statement upload belongs to (**Flytt** on the upload) is refused when one of its transfers already uses the new account: both sides of the transfer would land on the same account. Undo that transfer in **Tildel** first.

### Vipps reconciliation cascade

For Vipps payouts (the consolidated daily Utb. row in the bank statement), the reconciliation books a bilag per payer using this cascade (DIL-367). Vipps bilags are posted as soon as they are created, so they count in the reports immediately (BRY-339):

1. **Member + matching open invoice** → CR 1500 receivables + back-link `invoices.payment_id`. The faktura-status donut reflects the payment immediately.
2. **Amount → price-article match** → CR the mapped revenue account (3120 plassleie, 3200 gjestehavn, 3210 bobil/camping, 3300 tjenester such as slipping, etc.). Handles guest-slip × N nights, motorhome × N nights, sesongplass, slipping fees — the typical non-member walk-up payments. Only a single price matches: an exact once/year/season price, or one night/day/hour. An amount that fits only as several nights is left to the next step.
3. **Member resolved but no clear classification** → CR 1500 receivables for manual reconciliation.
4. **Fallback** → CR 3900 Andre inntekter. (Previously this was 2900, which implied "we owe the payer money" — wrong for revenue.)

Member resolution uses fuzzy normalization (æøå/diacritics, hyphens, case, whitespace) plus a full-name → first+last → unique-last-name cascade. Most recurring members resolve without operator intervention.

### Automatisk bokføring

Turn on **Bokfør og avstem automatisk** under **Admin → Økonomiinnstillinger → Automatisk bokføring** (on the **Faktura** tab, above **Betalingskonti**) and press **Lagre**. Saving asks for your two-factor code (or passkey). Only the treasurer and site admins can change it; it is off until someone turns it on.

With it on, Brygge books by itself, without anyone pressing a sync button, the payments it can match exactly. It books only what an upload, **Synk Vipps** or **Synkroniser** would have booked:

- Vipps payments that belong to an order (checkout), and the daily Vipps payouts once every payment in their settlement is booked (see [Vipps payouts clear by themselves](#vipps-payouts-clear-by-themselves)). Both only on the per-charge Vipps model; a club on the older model gets no Vipps booking from it;
- bank payments with the faktura's KID (whatever the amount, as on a bank upload), or with its faktura number in the text and the same amount;
- the unambiguous Vipps payments and bank payments without a KID, but only when their own switches are on ([Automatic Vipps booking](#automatic-vipps-booking-per-charge-tildel), [Automatic booking of bank payments without a KID](#automatic-booking-of-bank-payments-without-a-kid)). This switch does not turn those rules on: each still decides its own;
- transfers between the club's own bank accounts, which it prepares as **draft** bilag for you to post (see [Transfers between the club's own accounts](#transfers-between-the-clubs-own-accounts)). A year that still holds drafts cannot be closed.

A payment that only matches by the sender's name and amount is never booked by itself: that guess stays in **Tildel** for you, as before.

**When it runs.** At every start of Brygge (which includes every update) and once a night. Each run first fetches the last days from Vipps, then books. Card payments and refunds are booked within minutes of Stripe reporting them. A change of the switch takes effect from the next run. Turning it off stops the booking from the next run on; Brygge still fetches the Vipps reports as before, and everything stays in **Tildel** for you.

**How you see it.** What it booked carries the blue **Automatisk** badge in the Bilag list (see [Voided](#voided) for the badge), and the booker is **Automatisk bokføring**.

**Angre is final.** You can undo any of these bookings with **Angre** (or by annulling the bilag), as for a booking you made. Once you have undone one, Brygge never books that payment by itself again; book it yourself in **Tildel**. One exception: a Vipps payout deposit you undid with **Angre innbetalingen** is cleared by itself again once you book a payment of that settlement again, because that is how you tell Brygge you are done (see [Angre on a payment in a settlement that is already cleared](#angre-on-a-payment-in-a-settlement-that-is-already-cleared)).

**The year must exist.** It never creates a fiscal year. A payment dated in a year without a period, or in a closed or locked one, waits until you create or reopen the year, and Brygge emails the treasurer about it once (see [1. Fiscal period](#1-fiscal-period)). The first run after that books it.

**Synk Vipps while it runs.** Only one Vipps booking runs at a time. If you press **Synk Vipps** while the automatic run is booking Vipps payments, you may get *En Vipps-bokføring pågår allerede* or *Bokføringen venter* (see **Bokføringen venter** below). Wait a minute and press it again. The automatic run waits in the same way for a sync you started.

### Automatic Vipps booking (per-charge Tildel)

Turn on **Bokfør entydige Vipps-betalinger automatisk** under **Admin → Økonomiinnstillinger → Vipps**. After each Vipps upload and **Synk Vipps**, Brygge then books a payment by itself, but only when the match is clear:

- **The payer is a member with exactly one open faktura for the same amount.** The faktura is marked paid. The name must match exactly (or through a taught alias or a KID); close-but-not-exact names, and names two members share, are left for you. So is a payment made before the faktura's date, or to a faktura that already has a payment on it.
- **The amount is one price in one price category.** Examples: 1,600 kr is "Slipping <26 fot", or 300 kr is one night at 300 kr. The payment is booked to that category's income account. An amount that fits only as several nights (900 kr = 3 nights at 300 kr) is never booked by itself: it may as well be a price no item lists, so it stays in Tildel with the price item as a suggestion.

If an amount fits several categories (one night at a guest berth or a motorhome spot at the same price, for example), choose which category wins under **Når et beløp passer flere priskategorier**, or leave it for review. Prices for members only are booked automatically only when the payer is a known member.

Everything else stays in **Tildel**. The upload and Synk Vipps results list what was booked, and each line has **Angre**, which puts the payment back in Tildel and reopens the faktura. Once you have undone a payment (with **Angre**, or by annulling its bilag in the journal), Brygge never books it by itself again, also not a payment it booked from a checkout order: book it yourself in Tildel.

**Bokføringen venter.** Only one Vipps booking runs at a time. If another is still running when you upload or sync, Brygge waits up to ten seconds for it. Then:

- **Synk Vipps** does nothing and says *En Vipps-bokføring pågår allerede. Prøv igjen om et minutt.* Press it again shortly.
- A **Vipps upload**, a **bank statement upload**, **Synkroniser** and **Bokfør Vipps-utkast** keep what they did (the rows are imported, the other bookings are done), skip the Vipps booking and show *Bokføringen venter*. The next sync books what waited.

### Vipps payouts clear by themselves

You do not need to clear the daily Vipps payout (the **Utb. … Vippsnr …** deposit in the bank statement) by hand. As soon as every payment in that settlement is booked or dismissed (dismiss only a payment Vipps left out of the payout), the next **Synkroniser**, **Synk Vipps**, Vipps upload, bank statement upload or **Bokfør Vipps-utkast**, and the [automatic run](#automatisk-bokføring) when the club has it on, books the Vipps fee and the deposit, and the result shows how many payouts were cleared. A bank statement that brings the deposit after its payments were booked clears the payout on the upload itself. Payouts that stay open are listed with the reason:

- **Venter på belastninger** — some payments in the settlement are not booked: still in **Tildel**, or only a draft bilag (post it with **Bokfør Vipps-utkast**). Book or dismiss them and sync again.
- **Ingen regnskapsår for <år>** — the deposit is dated in a year that has no fiscal period yet. Nothing is booked. Create the year on the **Bilag** page (**Opprett periode**); the next sync clears the settlement and dates the deposit entry on the day the money arrived. A payment in such a year is not listed with this reason in the upload and **Synk Vipps** results: it stays in **Tildel** and is counted as needing review (rendering its reason is tracked in BRY-579). A year that exists but is closed gives **regnskapsperioden er lukket** instead: reopen the period on the same page first. A locked period (**regnskapsperioden er låst**) cannot be reopened in the app.
- **Ingen bankinnbetaling** — the bank statement with that deposit is not uploaded yet, or the deposit text has no Utb./Vippsnr reference.
- **Bare en foreløpig «Overførsel»** — the deposit is in the bank only as a provisional row (see below). Export that day again and upload it.
- **Ikke importert** — the bank deposit names a settlement whose Vipps export is not uploaded yet.
- **Innbetalingen ble angret av en person** — you undid this deposit's clearing (**Angre innbetalingen**, below), so Brygge leaves it. Book a payment of the settlement again and the next sync clears it, or clear it yourself with **Utlign utbetaling** on the deposit in Tildel.
- **Oppgjøret går ikke i null på Vipps-kontoen** — the booked payments, the Vipps fee and the deposit do not add up, so nothing is booked and the deposit stays open. There is nothing to press in the app for it yet. Two causes: a payment was dismissed although Vipps paid it out (the dismissal cannot be undone in the app yet: an operator undismisses it in the database, and BRY-573 tracks an in-app undo), or the settlement holds a refund or reversal made in the Vipps portal (booking such rows is tracked in BRY-574). Dismiss a Vipps payment only when Vipps left it out of the payout.

### Angre on a payment in a settlement that is already cleared

A reversing bilag (the one Brygge posts when a bilag is annulled or a Vipps payment is moved to another account, named *Reversering av bilag #N*) cannot be annulled itself: that would bring the original bilag back. The message names the original bilag. Post a new correcting bilag instead.

Once a Vipps payout is cleared, **Angre** on one of its payments is refused with a message naming the settlement (for example *Utb. 1234567 Vippsnr 123456*). The same goes for **Annuller** on that payment's bilag in the journal. The fee and the deposit are booked against the payment, so taking it back on its own would leave the Vipps clearing account (2900) with their amounts and no payment against them.

The message has an **Angre innbetalingen** button. After you confirm, it:

- voids the payout bilag of that settlement (DR bank / CR 2900),
- puts the bank deposit **Utb. … Vippsnr …** back in **Tildel**,
- keeps the Vipps fee bilag as it is.

Then the Angre you started runs again. Book the payment again (to the right faktura or account). Because you undid the deposit, Brygge does not clear it by itself again until you book a payment of that settlement: booking it again is what tells Brygge you are done. The next sync then clears the payout again once every payment in the settlement is booked, with a new bank bilag and no second fee. If you do not book a payment again (you dismissed it as refunded, for example), nothing clears the deposit by itself: clear it with **Utlign utbetaling** on the deposit in Tildel.

## Reference

- Pricing admin: `/admin/pricing`
- Faktura admin: `/admin/accounting/faktura`
- Member list (with status chips): `/admin/users`
- Accounting overview: `/admin/accounting`
