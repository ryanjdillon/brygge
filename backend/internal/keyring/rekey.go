package keyring

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// storedColumn is one database column that holds Cipher output. Every
// column encrypted with a keyring Cipher must be listed in storedColumns,
// or a rotation leaves its values under the previous key and dropping
// TOTP_ENCRYPTION_KEY_PREVIOUS makes them unreadable.
//
// The queries are literals, not built from the names, so no identifier is
// ever formatted into SQL.
type storedColumn struct {
	table, column string
	// selectSQL returns (id text, value bytea) for every non-NULL value.
	selectSQL string
	// updateSQL sets $1 where the id is $2 and the value is still $3.
	updateSQL string
	cipher    func(*Keyring) *Cipher
}

var storedColumns = []storedColumn{
	{
		table:     "users",
		column:    "totp_secret_encrypted",
		selectSQL: `SELECT id::text, totp_secret_encrypted FROM users WHERE totp_secret_encrypted IS NOT NULL`,
		updateSQL: `UPDATE users SET totp_secret_encrypted = $1 WHERE id = $2::uuid AND totp_secret_encrypted = $3`,
		cipher:    (*Keyring).TOTPSecrets,
	},
	{
		table:     "user_mail_credentials",
		column:    "jmap_password_encrypted",
		selectSQL: `SELECT user_id::text, jmap_password_encrypted FROM user_mail_credentials`,
		updateSQL: `UPDATE user_mail_credentials SET jmap_password_encrypted = $1, updated_at = now() WHERE user_id = $2::uuid AND jmap_password_encrypted = $3`,
		cipher:    (*Keyring).MailCredentials,
	},
}

// RekeyResult counts one column's values in a Rekey pass.
type RekeyResult struct {
	Table, Column string
	// Checked values were read; Rewritten were not under the current
	// derived key and are now; Failed opened under no known key and were
	// left as they are.
	Checked, Rewritten, Failed int
}

// Rekey writes every stored value that is not under the current derived
// key again under it: pre-BRY-698 values and values under the previous
// master key. It is idempotent. The API runs it at start only during a
// rotation (see RekeyOnStart). A value
// that changed after it was read is skipped, so a concurrent enrolment
// is not overwritten; the next start picks it up. On an error the results
// hold the counts so far, including the column that failed.
func Rekey(ctx context.Context, db *pgxpool.Pool, k *Keyring) ([]RekeyResult, error) {
	if k == nil {
		return nil, nil
	}
	results := make([]RekeyResult, 0, len(storedColumns))
	for _, sc := range storedColumns {
		res, err := rekeyColumn(ctx, db, sc, sc.cipher(k))
		results = append(results, res)
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

type storedValue struct {
	id    string
	value []byte
}

func rekeyColumn(ctx context.Context, db *pgxpool.Pool, sc storedColumn, c *Cipher) (RekeyResult, error) {
	res := RekeyResult{Table: sc.table, Column: sc.column}
	rows, err := db.Query(ctx, sc.selectSQL)
	if err != nil {
		return res, fmt.Errorf("rekey %s.%s: select: %w", sc.table, sc.column, err)
	}
	var values []storedValue
	for rows.Next() {
		var v storedValue
		if err := rows.Scan(&v.id, &v.value); err != nil {
			rows.Close()
			return res, fmt.Errorf("rekey %s.%s: scan: %w", sc.table, sc.column, err)
		}
		values = append(values, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("rekey %s.%s: rows: %w", sc.table, sc.column, err)
	}

	for _, v := range values {
		res.Checked++
		plain, current, err := c.Decrypt(v.value)
		if err != nil {
			res.Failed++
			continue
		}
		if current {
			continue
		}
		sealed, err := c.Encrypt(plain)
		if err != nil {
			return res, fmt.Errorf("rekey %s.%s: encrypt: %w", sc.table, sc.column, err)
		}
		tag, err := db.Exec(ctx, sc.updateSQL, sealed, v.id, v.value)
		if err != nil {
			return res, fmt.Errorf("rekey %s.%s: update: %w", sc.table, sc.column, err)
		}
		if tag.RowsAffected() == 1 {
			res.Rewritten++
		}
	}
	return res, nil
}
