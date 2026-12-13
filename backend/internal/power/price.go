package power

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Reading price sources (BRY-760).
const (
	// PriceOpenRound: the price per kWh of the club's draft round, as its
	// preview computes it.
	PriceOpenRound = "open_round"
	// PriceLastRound: the open round has no price yet (or there is none),
	// so the last issued round's price is used, and the amounts are
	// estimates.
	PriceLastRound = "last_round"
)

// ReadingPrice is the price per kWh the Forbruk list uses for the unbilled
// readings, and the round it comes from.
type ReadingPrice struct {
	UnitPrice   float64 `json:"unit_price"`
	Source      string  `json:"source"`
	RoundID     string  `json:"round_id"`
	PeriodStart string  `json:"period_start"`
	PeriodEnd   string  `json:"period_end"`
}

// UsageAmount is what a reading costs the member. Amount is nil when there
// is no price, or when the reading is under 0.5 kWh and so has no faktura
// line yet. Estimate is set when the amount uses a price that will not
// bill the reading: the last issued round's, or the open round's for a
// reading after its period end.
type UsageAmount struct {
	UsageID  string   `json:"usage_id"`
	Amount   *float64 `json:"amount"`
	Estimate bool     `json:"estimate"`
}

// UsageAmounts are the amounts of a page of the Forbruk list, and the
// price per kWh of its unbilled readings (nil when there is no round).
type UsageAmounts struct {
	Price *ReadingPrice `json:"price"`
	Items []UsageAmount `json:"items"`
}

// CurrentReadingPrice is the price per kWh an unbilled reading would bill
// at now: the open (draft) round's unit price when it has a cost and
// purchased kWh, computed as its preview computes it, else the last issued
// round's unit price. Nil when neither exists.
func CurrentReadingPrice(ctx context.Context, q Querier, clubID string) (*ReadingPrice, error) {
	var draftID string
	err := q.QueryRow(ctx,
		`SELECT id FROM power_billing_rounds WHERE club_id = $1 AND status = 'draft'`, clubID).Scan(&draftID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if draftID != "" {
		r, err := GetRound(ctx, q, clubID, draftID)
		if err != nil {
			return nil, err
		}
		p, err := previewRates(ctx, q, clubID, r)
		if err != nil {
			return nil, err
		}
		if p.UnitPrice != nil {
			return &ReadingPrice{UnitPrice: *p.UnitPrice, Source: PriceOpenRound,
				RoundID: r.ID, PeriodStart: r.PeriodStart, PeriodEnd: r.PeriodEnd}, nil
		}
	}
	var (
		price      ReadingPrice
		start, end time.Time
	)
	err = q.QueryRow(ctx,
		`SELECT id, period_start, period_end, unit_price::float8 FROM power_billing_rounds
		  WHERE club_id = $1 AND status = 'issued' AND unit_price IS NOT NULL
		  ORDER BY period_end DESC, issued_at DESC LIMIT 1`, clubID,
	).Scan(&price.RoundID, &start, &end, &price.UnitPrice)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	price.Source = PriceLastRound
	price.PeriodStart, price.PeriodEnd = formatDate(start), formatDate(end)
	return &price, nil
}

// ListUsageAmounts prices the rows ListUsage returns for the same filter,
// in the same order. A billed reading has the amount of its faktura line:
// its whole kWh times its round's unit price. An unbilled reading has its
// whole kWh times CurrentReadingPrice. Both go through lineAmount, the
// function the round preview uses.
func ListUsageAmounts(ctx context.Context, q Querier, clubID string, f UsageFilter) (UsageAmounts, error) {
	out := UsageAmounts{Items: []UsageAmount{}}
	usage, err := ListUsage(ctx, q, clubID, f)
	if err != nil || len(usage) == 0 {
		return out, err
	}
	if out.Price, err = CurrentReadingPrice(ctx, q, clubID); err != nil {
		return out, err
	}

	ids := make([]string, len(usage))
	for i, u := range usage {
		ids[i] = u.ID
	}
	type priced struct {
		billedKWh int
		roundUnit *float64
	}
	byID := make(map[string]priced, len(ids))
	rows, err := q.Query(ctx,
		`SELECT pu.id, `+billedKWhSQL+`, r.unit_price::float8
		   FROM power_usage pu
		   LEFT JOIN power_billing_rounds r ON r.id = pu.billing_round_id AND pu.invoice_id IS NOT NULL
		  WHERE pu.club_id = $1 AND pu.id = ANY($2::uuid[])`, clubID, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id string
			p  priced
		)
		if err := rows.Scan(&id, &p.billedKWh, &p.roundUnit); err != nil {
			return out, err
		}
		byID[id] = p
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	for _, u := range usage {
		a := UsageAmount{UsageID: u.ID}
		p := byID[u.ID]
		switch {
		case u.InvoiceID != nil:
			if p.roundUnit != nil {
				amount := lineAmount(p.billedKWh, priceOre(p.roundUnit))
				a.Amount = &amount
			}
		case out.Price != nil && p.billedKWh >= 1:
			amount := lineAmount(p.billedKWh, priceOre(&out.Price.UnitPrice))
			a.Amount = &amount
			a.Estimate = out.Price.Source == PriceLastRound || u.ReadingDate > out.Price.PeriodEnd
		}
		out.Items = append(out.Items, a)
	}
	return out, nil
}
