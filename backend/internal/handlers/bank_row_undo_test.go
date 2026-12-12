package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// «Angre bilag» (BRY-735): a refusal is 409 with its code and Norwegian
// text, a row with no bilag 409 not_booked, a foreign row 404.
func TestWriteUnassignError(t *testing.T) {
	refusal := &accounting.BankUndoRefusal{Code: accounting.BankUndoPowerRound, Msg: "Betalingen telles som strømkostnad."}
	cases := []struct {
		name     string
		err      error
		status   int
		code     string
		errorMsg string
	}{
		{"refusal", fmt.Errorf("undo: %w", refusal), http.StatusConflict, "power_round", refusal.Msg},
		{"not booked", accounting.ErrBankRowNotAssigned, http.StatusConflict, "not_booked", ""},
		{"not found", accounting.ErrBankRowNotFound, http.StatusNotFound, "", ""},
		{"reference", accounting.ErrReferencePeriod, http.StatusConflict, "reference_period", ""},
		{"unknown", fmt.Errorf("load bookings: %w", errors.New("connection reset")), http.StatusInternalServerError, "", "internal error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeUnassignError(rec, zerolog.Nop(), "row-1", c.err)
			if rec.Code != c.status {
				t.Fatalf("status = %d, want %d", rec.Code, c.status)
			}
			var body map[string]string
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if c.code != "" && body["code"] != c.code {
				t.Errorf("code = %q, want %q", body["code"], c.code)
			}
			if c.errorMsg != "" && body["error"] != c.errorMsg {
				t.Errorf("error = %q, want %q", body["error"], c.errorMsg)
			}
		})
	}
}
