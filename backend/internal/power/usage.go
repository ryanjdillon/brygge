package power

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

// Usage is one reading: the kWh an outlet used since its previous reading.
// UserID is the member the outlet was assigned to when the row was entered;
// the row bills that member. InvoiceID is nil while the row is unbilled.
type Usage struct {
	ID                  string  `json:"id"`
	OutletID            string  `json:"outlet_id"`
	OutletLabel         string  `json:"outlet_label"`
	OutletIsPlaceholder bool    `json:"outlet_is_placeholder"`
	UserID              string  `json:"user_id"`
	MemberName          string  `json:"member_name"`
	ReadingDate         string  `json:"reading_date"`
	KWh                 float64 `json:"kwh"`
	Source              string  `json:"source"`
	Note                string  `json:"note"`
	EnteredByName       *string `json:"entered_by_name"`
	InvoiceID           *string `json:"invoice_id"`
	InvoiceNumber       *int    `json:"invoice_number"`
	BillingRoundID      *string `json:"billing_round_id"`
	CreatedAt           string  `json:"created_at"`
}

const usageSelect = `
	SELECT pu.id, pu.outlet_id, o.label, o.is_placeholder, pu.user_id, COALESCE(u.full_name, u.email),
	       pu.reading_date, pu.kwh::float8, pu.source, pu.note, COALESCE(eb.full_name, eb.email),
	       pu.invoice_id, i.invoice_number, pu.billing_round_id, pu.created_at
	  FROM power_usage pu
	  JOIN power_outlets o ON o.id = pu.outlet_id
	  JOIN users u ON u.id = pu.user_id
	  LEFT JOIN users eb ON eb.id = pu.entered_by
	  LEFT JOIN invoices i ON i.id = pu.invoice_id`

func scanUsage(row pgx.Row) (Usage, error) {
	var (
		u       Usage
		reading time.Time
		created time.Time
	)
	if err := row.Scan(&u.ID, &u.OutletID, &u.OutletLabel, &u.OutletIsPlaceholder, &u.UserID, &u.MemberName,
		&reading, &u.KWh, &u.Source, &u.Note, &u.EnteredByName,
		&u.InvoiceID, &u.InvoiceNumber, &u.BillingRoundID, &created); err != nil {
		return Usage{}, err
	}
	u.ReadingDate = formatDate(reading)
	u.CreatedAt = created.UTC().Format(time.RFC3339)
	return u, nil
}

// UsageFilter narrows ListUsage. Empty fields do not filter.
type UsageFilter struct {
	// Billed: "unbilled", "billed" or "" for both.
	Billed   string
	UserID   string
	OutletID string
	Limit    int
	Offset   int
}

// ListUsage returns usage rows, newest reading first.
func ListUsage(ctx context.Context, q Querier, clubID string, f UsageFilter) ([]Usage, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	rows, err := q.Query(ctx, usageSelect+`
	 WHERE pu.club_id = $1
	   AND ($2 = '' OR ($2 = 'unbilled' AND pu.invoice_id IS NULL) OR ($2 = 'billed' AND pu.invoice_id IS NOT NULL))
	   AND ($3 = '' OR pu.user_id::text = $3)
	   AND ($4 = '' OR pu.outlet_id::text = $4)
	 ORDER BY pu.reading_date DESC, lower(o.label), pu.created_at DESC
	 LIMIT $5 OFFSET $6`,
		clubID, f.Billed, f.UserID, f.OutletID, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Usage{}
	for rows.Next() {
		u, err := scanUsage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// GetUsage returns one usage row of the club, or not_found.
func GetUsage(ctx context.Context, q Querier, clubID, usageID string) (Usage, error) {
	u, err := scanUsage(q.QueryRow(ctx, usageSelect+` WHERE pu.club_id = $1 AND pu.id::text = $2`, clubID, usageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, refuse(CodeNotFound, "usage row not found")
	}
	return u, err
}

// normalizeKWh checks a reading and rounds it to the column's 3 decimals.
func normalizeKWh(kwh float64) (float64, error) {
	if math.IsNaN(kwh) || math.IsInf(kwh, 0) || kwh <= 0 || kwh > MaxKWh {
		return 0, refuse(CodeInvalidKWh, "kWh must be above 0 and at most 100000")
	}
	kwh = math.Round(kwh*1000) / 1000
	if kwh <= 0 {
		return 0, refuse(CodeInvalidKWh, "kWh must be above 0 and at most 100000")
	}
	return kwh, nil
}

// checkReadingDate refuses a reading date after tomorrow (a day of slack
// for the time zone) or before 2000.
func checkReadingDate(d time.Time) error {
	if d.After(time.Now().AddDate(0, 0, 1)) || d.Year() < 2000 {
		return refuse(CodeInvalidDate, "the reading date is in the future or not a real date")
	}
	return nil
}

// UsageInput is one quick entry from the havnesjef's list.
type UsageInput struct {
	UserID string
	// OutletID is optional. Without it the member's active outlet is used;
	// a member with none gets a new placeholder outlet assigned.
	OutletID    string
	ReadingDate time.Time
	KWh         float64
	Note        string
	Source      string
}

// UsageCreated is what CreateUsage stored. NewOutlet and NewAssignment are
// set when the entry created a placeholder outlet or assigned one.
type UsageCreated struct {
	Usage         Usage
	NewOutlet     *Outlet
	NewAssignment *Assignment
}

// CreateUsage stores a reading for a member. It finds the outlet: the one
// given (assigned to the member, or unassigned and then assigned to them),
// else the member's one active outlet, else a new placeholder outlet that
// it assigns to the member. A member with more than one active outlet must
// name the outlet (outlet_ambiguous).
func CreateUsage(ctx context.Context, tx pgx.Tx, clubID, actorID string, in UsageInput) (UsageCreated, error) {
	var res UsageCreated
	kwh, err := normalizeKWh(in.KWh)
	if err != nil {
		return res, err
	}
	if err := checkReadingDate(in.ReadingDate); err != nil {
		return res, err
	}
	note, err := normalizeNote(in.Note)
	if err != nil {
		return res, err
	}
	source := in.Source
	if source == "" {
		source = SourceManual
	}
	if in.UserID, _, err = member(ctx, tx, clubID, in.UserID); err != nil {
		return res, err
	}
	outletID, err := resolveOutlet(ctx, tx, clubID, actorID, in, &res)
	if err != nil {
		return res, err
	}
	if err := checkReadingInAssignment(ctx, tx, outletID, in.ReadingDate); err != nil {
		return res, err
	}

	var actor *string
	if actorID != "" {
		actor = &actorID
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO power_usage (club_id, outlet_id, user_id, reading_date, kwh, source, note, entered_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		clubID, outletID, in.UserID, in.ReadingDate, kwh, source, note, actor).Scan(&id)
	if isUniqueViolation(err, "idx_power_usage_outlet_date") {
		return res, refuse(CodeDuplicateReading, "the outlet already has a reading on that date")
	}
	if err != nil {
		return res, err
	}
	res.Usage, err = GetUsage(ctx, tx, clubID, id)
	return res, err
}

// resolveOutlet finds the outlet of a quick entry (see CreateUsage) and
// records on res any outlet or assignment it made.
func resolveOutlet(ctx context.Context, tx pgx.Tx, clubID, actorID string, in UsageInput, res *UsageCreated) (string, error) {
	// An outlet the entry assigns is assigned from the reading date (or today,
	// for a reading dated tomorrow), so a backfilled reading falls inside the
	// member's assignment.
	from := in.ReadingDate
	if now := localToday(); now.Before(from) {
		from = now
	}
	if in.OutletID != "" {
		o, err := lockOutlet(ctx, tx, clubID, in.OutletID)
		if err != nil {
			return "", err
		}
		switch {
		case !o.Active:
			return "", refuse(CodeOutletInactive, "the outlet is inactive")
		case o.Assignment == nil:
			a, err := assignLocked(ctx, tx, clubID, actorID, o, in.UserID, from)
			if err != nil {
				return "", err
			}
			res.NewAssignment = &a
		case o.Assignment.UserID != in.UserID:
			return "", refuse(CodeOutletAssigned, "the outlet is assigned to another member")
		}
		return o.ID, nil
	}
	ids, err := memberActiveOutlets(ctx, tx, clubID, in.UserID)
	if err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		o, err := CreateOutlet(ctx, tx, clubID, OutletInput{})
		if err != nil {
			return "", err
		}
		a, err := assignLocked(ctx, tx, clubID, actorID, o, in.UserID, from)
		if err != nil {
			return "", err
		}
		o.Assignment = &a
		res.NewOutlet, res.NewAssignment = &o, &a
		return o.ID, nil
	case 1:
		return ids[0], nil
	default:
		return "", refuse(CodeOutletAmbiguous, "the member has more than one outlet; pick one")
	}
}

// checkReadingInAssignment refuses a reading dated before the outlet's
// active assignment began: it would bill the new holder for the previous
// holder's power.
func checkReadingInAssignment(ctx context.Context, tx pgx.Tx, outletID string, reading time.Time) error {
	var on *time.Time
	if err := tx.QueryRow(ctx,
		`SELECT assigned_on FROM power_outlet_assignments WHERE outlet_id = $1 AND released_on IS NULL`, outletID,
	).Scan(&on); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if on != nil && reading.Before(*on) {
		return refuse(CodeReadingBeforeAssignment, fmt.Sprintf(
			"the reading date is before the outlet's assignment to this member (from %s); enter it on the previous holder or fix the assignment date",
			formatDate(*on)))
	}
	return nil
}

// localToday is today's date in the server's time zone (the club's; see
// nix/host.nix time.timeZone) as a UTC midnight, the form the parsed dates
// of this package take.
func localToday() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// lockUnbilledUsage locks a usage row and refuses one a faktura billed.
func lockUnbilledUsage(ctx context.Context, tx pgx.Tx, clubID, usageID string) (Usage, error) {
	var id string
	err := tx.QueryRow(ctx,
		`SELECT id FROM power_usage WHERE club_id = $1 AND id::text = $2 FOR UPDATE`,
		clubID, usageID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, refuse(CodeNotFound, "usage row not found")
	}
	if err != nil {
		return Usage{}, err
	}
	u, err := GetUsage(ctx, tx, clubID, id)
	if err != nil {
		return Usage{}, err
	}
	if u.InvoiceID != nil {
		return Usage{}, refuse(CodeUsageBilled, "a faktura has billed this row; it cannot change")
	}
	return u, nil
}

// UsagePatch changes an unbilled usage row. Nil fields stay as they are.
type UsagePatch struct {
	ReadingDate *time.Time
	KWh         *float64
	Note        *string
}

// UpdateUsage changes an unbilled usage row.
func UpdateUsage(ctx context.Context, tx pgx.Tx, clubID, usageID string, p UsagePatch) (before, after Usage, err error) {
	if before, err = lockUnbilledUsage(ctx, tx, clubID, usageID); err != nil {
		return
	}
	reading, _ := time.Parse(DateLayout, before.ReadingDate)
	kwh, note := before.KWh, before.Note
	if p.ReadingDate != nil {
		if err = checkReadingDate(*p.ReadingDate); err != nil {
			return
		}
		reading = *p.ReadingDate
	}
	if p.KWh != nil {
		if kwh, err = normalizeKWh(*p.KWh); err != nil {
			return
		}
	}
	if p.Note != nil {
		if note, err = normalizeNote(*p.Note); err != nil {
			return
		}
	}
	_, err = tx.Exec(ctx,
		`UPDATE power_usage SET reading_date = $3, kwh = $4, note = $5, updated_at = now()
		  WHERE club_id = $1 AND id = $2 AND invoice_id IS NULL`,
		clubID, before.ID, reading, kwh, note)
	if isUniqueViolation(err, "idx_power_usage_outlet_date") {
		err = refuse(CodeDuplicateReading, "the outlet already has a reading on that date")
		return
	}
	if err != nil {
		return
	}
	after, err = GetUsage(ctx, tx, clubID, before.ID)
	return
}

// DeleteUsage removes an unbilled usage row and returns it.
func DeleteUsage(ctx context.Context, tx pgx.Tx, clubID, usageID string) (Usage, error) {
	u, err := lockUnbilledUsage(ctx, tx, clubID, usageID)
	if err != nil {
		return Usage{}, err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM power_usage WHERE club_id = $1 AND id = $2 AND invoice_id IS NULL`, clubID, u.ID); err != nil {
		return Usage{}, err
	}
	return u, nil
}
