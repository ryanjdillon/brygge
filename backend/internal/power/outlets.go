package power

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Assignment is one period an outlet was assigned to a member. ReleasedOn
// is nil while the assignment is active.
type Assignment struct {
	ID         string  `json:"id"`
	OutletID   string  `json:"outlet_id"`
	UserID     string  `json:"user_id"`
	MemberName string  `json:"member_name"`
	AssignedOn string  `json:"assigned_on"`
	ReleasedOn *string `json:"released_on"`
}

// Outlet is a power outlet on the dock with its active assignment, if any,
// and the kWh entered on it that no faktura has billed yet.
type Outlet struct {
	ID            string      `json:"id"`
	Label         string      `json:"label"`
	IsPlaceholder bool        `json:"is_placeholder"`
	Note          string      `json:"note"`
	Active        bool        `json:"active"`
	Assignment    *Assignment `json:"assignment"`
	UnbilledKWh   float64     `json:"unbilled_kwh"`
	UnbilledCount int         `json:"unbilled_count"`
}

const outletSelect = `
	SELECT o.id, o.label, o.is_placeholder, o.note, o.active,
	       a.id, a.user_id, COALESCE(u.full_name, u.email), a.assigned_on,
	       COALESCE(ub.kwh, 0)::float8, COALESCE(ub.n, 0)
	  FROM power_outlets o
	  LEFT JOIN power_outlet_assignments a ON a.outlet_id = o.id AND a.released_on IS NULL
	  LEFT JOIN users u ON u.id = a.user_id
	  LEFT JOIN LATERAL (
	        SELECT SUM(pu.kwh) AS kwh, COUNT(*) AS n FROM power_usage pu
	         WHERE pu.outlet_id = o.id AND pu.invoice_id IS NULL) ub ON true`

func scanOutlet(row pgx.Row) (Outlet, error) {
	var (
		o          Outlet
		aID, aUser *string
		aName      *string
		aOn        *time.Time
	)
	if err := row.Scan(&o.ID, &o.Label, &o.IsPlaceholder, &o.Note, &o.Active,
		&aID, &aUser, &aName, &aOn, &o.UnbilledKWh, &o.UnbilledCount); err != nil {
		return Outlet{}, err
	}
	if aID != nil {
		o.Assignment = &Assignment{ID: *aID, OutletID: o.ID, UserID: *aUser, AssignedOn: formatDate(*aOn)}
		if aName != nil {
			o.Assignment.MemberName = *aName
		}
	}
	return o, nil
}

// ListOutlets returns the club's outlets, active ones first, by label.
func ListOutlets(ctx context.Context, q Querier, clubID string) ([]Outlet, error) {
	rows, err := q.Query(ctx, outletSelect+`
	 WHERE o.club_id = $1
	 ORDER BY o.active DESC, o.is_placeholder, lower(o.label)`, clubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Outlet{}
	for rows.Next() {
		o, err := scanOutlet(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// GetOutlet returns one outlet of the club, or not_found.
func GetOutlet(ctx context.Context, q Querier, clubID, outletID string) (Outlet, error) {
	o, err := scanOutlet(q.QueryRow(ctx, outletSelect+` WHERE o.club_id = $1 AND o.id::text = $2`, clubID, outletID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Outlet{}, refuse(CodeNotFound, "outlet not found")
	}
	return o, err
}

// lockOutlet locks the outlet row for the rest of tx and returns it.
func lockOutlet(ctx context.Context, tx pgx.Tx, clubID, outletID string) (Outlet, error) {
	var id string
	err := tx.QueryRow(ctx,
		`SELECT id FROM power_outlets WHERE club_id = $1 AND id::text = $2 FOR UPDATE`,
		clubID, outletID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Outlet{}, refuse(CodeNotFound, "outlet not found")
	}
	if err != nil {
		return Outlet{}, err
	}
	return GetOutlet(ctx, tx, clubID, id)
}

// nextPlaceholderLabel returns the club's next free placeholder label
// (U-001, U-002, ...). The caller holds the club's label lock.
func nextPlaceholderLabel(ctx context.Context, tx pgx.Tx, clubID string) (string, error) {
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('power_outlet_label:' || $1::text))`, clubID); err != nil {
		return "", fmt.Errorf("locking outlet labels: %w", err)
	}
	var n int
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(substring(label FROM '^[Uu]-([0-9]{1,9})$')::int), 0) + 1
		   FROM power_outlets WHERE club_id = $1`, clubID,
	).Scan(&n); err != nil {
		return "", fmt.Errorf("next placeholder label: %w", err)
	}
	return fmt.Sprintf("U-%03d", n), nil
}

// OutletInput creates an outlet. An empty Label makes a placeholder outlet
// with a generated label.
type OutletInput struct {
	Label string
	Note  string
}

// CreateOutlet stores a new active outlet.
func CreateOutlet(ctx context.Context, tx pgx.Tx, clubID string, in OutletInput) (Outlet, error) {
	note, err := normalizeNote(in.Note)
	if err != nil {
		return Outlet{}, err
	}
	label := in.Label
	placeholder := label == ""
	if placeholder {
		if label, err = nextPlaceholderLabel(ctx, tx, clubID); err != nil {
			return Outlet{}, err
		}
	} else if label, err = normalizeLabel(label); err != nil {
		return Outlet{}, err
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO power_outlets (club_id, label, is_placeholder, note)
		 VALUES ($1, $2, $3, $4) RETURNING id`,
		clubID, label, placeholder, note).Scan(&id)
	if isUniqueViolation(err, "idx_power_outlets_club_label") {
		return Outlet{}, refuse(CodeLabelTaken, "another outlet has that label")
	}
	if err != nil {
		return Outlet{}, err
	}
	return GetOutlet(ctx, tx, clubID, id)
}

// OutletPatch changes an outlet. Nil fields stay as they are.
type OutletPatch struct {
	Label  *string
	Note   *string
	Active *bool
}

// UpdateOutlet changes an outlet. A new label is a real ID, so it clears
// is_placeholder. An outlet with an active assignment cannot be made
// inactive; release it first.
func UpdateOutlet(ctx context.Context, tx pgx.Tx, clubID, outletID string, p OutletPatch) (before, after Outlet, err error) {
	if before, err = lockOutlet(ctx, tx, clubID, outletID); err != nil {
		return
	}
	label, placeholder, note, active := before.Label, before.IsPlaceholder, before.Note, before.Active
	if p.Label != nil {
		if label, err = normalizeLabel(*p.Label); err != nil {
			return
		}
		if label != before.Label {
			placeholder = false
		}
	}
	if p.Note != nil {
		if note, err = normalizeNote(*p.Note); err != nil {
			return
		}
	}
	if p.Active != nil {
		active = *p.Active
		if !active && before.Assignment != nil {
			err = refuse(CodeOutletAssigned, "release the outlet before you make it inactive")
			return
		}
	}
	_, err = tx.Exec(ctx,
		`UPDATE power_outlets SET label = $3, is_placeholder = $4, note = $5, active = $6, updated_at = now()
		  WHERE club_id = $1 AND id = $2`,
		clubID, before.ID, label, placeholder, note, active)
	if isUniqueViolation(err, "idx_power_outlets_club_label") {
		err = refuse(CodeLabelTaken, "another outlet has that label")
		return
	}
	if err != nil {
		return
	}
	after, err = GetOutlet(ctx, tx, clubID, before.ID)
	return
}

// AssignOutlet assigns an unassigned, active outlet to a member from the
// given date.
func AssignOutlet(ctx context.Context, tx pgx.Tx, clubID, actorID, outletID, userID string, on time.Time) (Assignment, error) {
	o, err := lockOutlet(ctx, tx, clubID, outletID)
	if err != nil {
		return Assignment{}, err
	}
	return assignLocked(ctx, tx, clubID, actorID, o, userID, on)
}

func assignLocked(ctx context.Context, tx pgx.Tx, clubID, actorID string, o Outlet, userID string, on time.Time) (Assignment, error) {
	if !o.Active {
		return Assignment{}, refuse(CodeOutletInactive, "the outlet is inactive")
	}
	if o.Assignment != nil {
		return Assignment{}, refuse(CodeOutletAssigned, "the outlet is assigned to another member; release it first")
	}
	userID, name, err := member(ctx, tx, clubID, userID)
	if err != nil {
		return Assignment{}, err
	}
	a := Assignment{OutletID: o.ID, UserID: userID, MemberName: name, AssignedOn: formatDate(on)}
	var actor *string
	if actorID != "" {
		actor = &actorID
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO power_outlet_assignments (club_id, outlet_id, user_id, assigned_on, created_by)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		clubID, o.ID, userID, on, actor).Scan(&a.ID)
	if isUniqueViolation(err, "idx_power_outlet_assignments_active") {
		return Assignment{}, refuse(CodeOutletAssigned, "the outlet is assigned to another member; release it first")
	}
	return a, err
}

// ReleaseOutlet ends the outlet's active assignment on the given date.
func ReleaseOutlet(ctx context.Context, tx pgx.Tx, clubID, outletID string, on time.Time) (Assignment, error) {
	o, err := lockOutlet(ctx, tx, clubID, outletID)
	if err != nil {
		return Assignment{}, err
	}
	if o.Assignment == nil {
		return Assignment{}, refuse(CodeOutletNotAssigned, "the outlet is not assigned")
	}
	a := *o.Assignment
	if formatDate(on) < a.AssignedOn {
		return Assignment{}, refuse(CodeInvalidDate, "the release date is before the assignment date")
	}
	if _, err := tx.Exec(ctx,
		`UPDATE power_outlet_assignments SET released_on = $3 WHERE club_id = $1 AND id = $2`,
		clubID, a.ID, on); err != nil {
		return Assignment{}, err
	}
	a.ReleasedOn = formatDatePtr(&on)
	return a, nil
}

// ListAssignments returns the outlet's assignment history, newest first.
func ListAssignments(ctx context.Context, q Querier, clubID, outletID string) ([]Assignment, error) {
	if _, err := GetOutlet(ctx, q, clubID, outletID); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx,
		`SELECT a.id, a.outlet_id, a.user_id, COALESCE(u.full_name, u.email), a.assigned_on, a.released_on
		   FROM power_outlet_assignments a JOIN users u ON u.id = a.user_id
		  WHERE a.club_id = $1 AND a.outlet_id::text = $2
		  ORDER BY a.released_on IS NULL DESC, a.assigned_on DESC, a.created_at DESC`,
		clubID, outletID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Assignment{}
	for rows.Next() {
		var (
			a        Assignment
			on       time.Time
			released *time.Time
		)
		if err := rows.Scan(&a.ID, &a.OutletID, &a.UserID, &a.MemberName, &on, &released); err != nil {
			return nil, err
		}
		a.AssignedOn = formatDate(on)
		a.ReleasedOn = formatDatePtr(released)
		out = append(out, a)
	}
	return out, rows.Err()
}

// memberActiveOutlets returns the ids of the active outlets assigned to the
// member, by label.
func memberActiveOutlets(ctx context.Context, tx pgx.Tx, clubID, userID string) ([]string, error) {
	rows, err := tx.Query(ctx,
		`SELECT o.id FROM power_outlet_assignments a JOIN power_outlets o ON o.id = a.outlet_id
		  WHERE a.club_id = $1 AND a.user_id::text = $2 AND a.released_on IS NULL AND o.active
		  ORDER BY lower(o.label)`, clubID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
