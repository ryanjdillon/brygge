# Strøm: outlets, readings and billing

Audience: the harbor master (havnesjef), who enters the readings, and the treasurer, who bills them. The page is **Admin → Havn → Strøm**. Every board member can open it; only the roles below can change it.

The decisions behind the billing are in [ACC-16](../adr/accounting.md#acc-16-power-is-billed-per-kwh-at-cost-plus-a-club-markup-from-the-harbor-masters-readings).

## Who does what

| Tab | Who can change it |
|---|---|
| **Uttak** (outlets) | Harbor master, admin |
| **Forbruk** (readings) | Harbor master, admin |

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

An outlet has one reading per date. You can change or delete a reading until a faktura has billed it. The list shows **Ufakturert** for readings not billed yet, and the faktura number for billed ones.
