# power

Power outlets on the docks, who each outlet is assigned to, and the kWh each outlet used ([ACC-16](../../../docs/adr/accounting.md#acc-16-power-is-billed-per-kwh-at-cost-plus-a-club-markup-from-the-harbor-masters-readings)). The HTTP layer is `handlers/power.go`; this package holds the rules. Tables: migration 000147 ([database.md](../../../docs/developer/database.md)). User guide: [docs/user/power.md](../../../docs/user/power.md).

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
| no outlet | no active outlet | makes a placeholder outlet, assigns it, uses it |
| no outlet | one active outlet | that outlet |
| no outlet | several | 409 `outlet_ambiguous` |

kWh is stored as entered (NUMERIC, 3 decimals, above 0, at most `MaxKWh`). A reading date after tomorrow is refused. One reading per outlet and date.

A reading with `invoice_id` set is billed and never changes: `UpdateUsage` and `DeleteUsage` lock the row and refuse it with `usage_billed`.

## Common misses

- Compare member ids through `member()`, which returns the canonical id; the request's spelling may differ in case.
- A new refusal code needs a status in `handlers/power.go` (`powerStatus`, default 400), a row in [enums.md](../../../docs/developer/reference/enums.md#power-refusal-codes-no-column-bry-721), the `POWER_ERROR_CODES` list and `power.errors.<code>` in all 8 locale files.
