# User docs

Audience: site admins running club setup / data correction in the app, board members, and members. Operating the running app from the frontend — not deploying or coding it.

Cross-audience navigation: see [`../index.md`](../index.md).

| Document | Description |
|----------|-------------|
| [faktura.md](faktura.md) | Treasurer's guide to the invoicing module (price catalogue, send, reconcile, card refunds and disputes) |
| [supplier-invoices.md](supplier-invoices.md) | Treasurer's guide to booking supplier invoices (inngående fakturaer): bank import, **Lag bilag** in **Tildel**, keeping the PDF, getting PDFs from Fjordkraft Min Bedrift, and what is planned |
| [vat.md](vat.md) | The club's MVA status, no MVA on fakturas, resale of power to members, momskompensasjon and frivillig strømstøtte |
| [migrating-from-previous-system.md](migrating-from-previous-system.md) | Treasurer + operator guide to moving from a previous accounting system: exports, faktura import, open items, opening balance, the reference year |
| [join.md](join.md) | The self-service **Bli medlem** flow, for joiners and the board: opening joining (**Innmeldingspris**, publishing the four legal documents as plain text and where each is shown, the municipality numbers), the form and address check, paying online or by bank KID, the board's emails and their address, what each confirmation-link error means, and the 60-day expiry |
| [members.md](members.md) | Board's guide to the Members page signals: the **Søkjarar** and **Ny i år** filters, the **Medlem sidan** column, the **Kan ikkje melde seg inn att** mark and the email rejected badge |
| [membership.md](membership.md) | Member's guide to cancelling online (**Meld deg ut**) and undoing it, and the board's follow-up: the notices, the **Utmeld** badge, dues runs, the 1 January deactivation and taking a member back |
| [payments-overview.md](payments-overview.md) | The Payments page: reading it, and setting up its filter groups (names, icons, order, prices) |
| [harbor-share-import.md](harbor-share-import.md) | Site admin's guide to importing harbor share (moloandel) owners from the member sheet: the CSV UTF-8 file format and the preview |
| [harbor-qr.md](harbor-qr.md) | Harbor master's guide to QR payment targets: full-page posters and 2/4/6-up card sheets |
| [power-billing.md](power-billing.md) | **Strøm**: the harbor master's outlets and readings (placeholder outlet IDs, quick entry from the havnesjef's list) and the treasurer's billing round |
| [iphone-notifications.md](iphone-notifications.md) | **Brygge på iPhone**: adding Brygge to the Home Screen so push notifications work on iPhone and iPad, **Send testvarsel**, and what its result means |
| [setting-up-email.md](setting-up-email.md) | Member + board guide to reading and sending club mail in Apple Mail, Outlook, Gmail, Thunderbird, etc. |

## Treasurer: what to report and when

What a non-profit association (forening) like the club must report or apply for each year. It assumes the club is not MVA-registered, has no employees and is run by volunteers. A row marked **to confirm** has no source that settles whether it applies or when; the board checks it. Sources were read on 2026-12-06.

| Item | Normal deadline | Who receives it | Covered in |
|------|-----------------|-----------------|------------|
| Momskompensasjon (VAT compensation) for the previous year | 1 September ([forskrift § 12](https://lovdata.no/dokument/LTI/forskrift/2025-12-18-2719)). The club is a KNBF member until the årsmøte decides otherwise (KBL-40), so KNBF's earlier deadline applies: 15 June on [its general page](https://www.knbf.no/foreningsfordeler/momskompensasjon/), 1 July [in 2026](https://www.knbf.no/2026/06/05/sok-momskompensasjon-for-2026/) | Lotteri- og stiftelsestilsynet, or KNBF | [vat.md](vat.md#momskompensasjon-vat-compensation) |
| Frivillig strømstøtte (power support) for the club's own power use | Each quarter; Q3 2026 closed 11 November 2026 ([Lottstift](https://lottstift.no/stromstotte/), [forskrift § 5](https://lovdata.no/dokument/SF/forskrift/2022-07-01-1283)). A missed round is lost | Lotteri- og stiftelsestilsynet | [vat.md](vat.md#frivillig-strømstøtte-power-support) |
| Check of the MVA registration limit | When covered sales pass 50 000 kr in twelve months (140 000 kr for charitable and public-benefit organisations) ([mval § 2-1](https://lovdata.no/lov/2009-06-19-58/§2-1)) | Skatteetaten (registration) | [vat.md](vat.md#the-clubs-mva-status) |
| Annual accounts to Regnskapsregisteret | 30 September for a calendar year, **only if** the club has taken on this duty in Frivillighetsregisteret ([Brreg](https://www.brreg.no/en/submission-of-annual-accounts/reporting-obligations-to-the-register-of-company-accounts/submission-of-annual-accounts-for-non-profit-organisations/)). **To confirm:** has the club taken it on? | Brønnøysundregistrene | — |
| Skattemelding for the club | **Only if** the club has taxable business income: gross turnover from activity outside its purpose above 140 000 kr (charitable and public-benefit) or 70 000 kr (others) a year ([Skatteetaten](https://www.skatteetaten.no/en/business-and-organisation/reporting-and-industries/industries-special-regulations/voluntary-and-non-profit-organisations/tax-exempt-organisations/)). **To confirm:** the deadline, and whether power resale counts | Skatteetaten | [vat.md](vat.md#resale-of-power-to-members) |
| A-melding for fees (honorar) or pay | **Only if** the club pays a person more than 10 000 kr in a year ([Skatteetaten](https://www.skatteetaten.no/en/business-and-organisation/employer/the-a-melding/the-a-melding-guide/special-groups/tax-free-organisations/)). **To confirm:** the deadline | Skatteetaten | — |
| Beneficial owners (reelle rettighetshavere) | **Only** associations with business activity or accounting obligations must report; with four or more members there are normally none ([Brreg](https://www.brreg.no/en/beneficial-owners/beneficial-owners-in-a-club-or-association/)). **To confirm:** whether the club must report, and the deadline | Brønnøysundregistrene | — |
| Annual meeting, annual accounts (årsregnskap), auditor's statement | Per vedtekter (the bylaws). Momskompensasjon needs the approved accounts and the revisjonsberetning | The members | [vat.md](vat.md#attachments-and-audit) |
| Member billing: dues and slip rent | Once a year, before the season | Members | [faktura.md](faktura.md#generating-fakturas--bulk) |
| Member billing: power | About twice a year | Members | [power-billing.md](power-billing.md) |
