package mail

// Per-user Stalwart principal provisioning (DIL-321). Maps each
// Brygge user to a Stalwart `individual` principal with a stored
// service password, so the DIL-277 read path can authenticate as the
// user and the DIL-276 reconciler can target the user's JMAP id in
// shareWith grants.
//
// Stalwart 0.15 has no OAuth grant that lets an admin mint a token
// on a user's behalf — verified in DIL-276 verification — so
// per-user Basic auth using a server-generated service password is
// the practical authentication mechanism. The password lives
// encrypted-at-rest in `user_mail_credentials` (with the keyring's
// mail-credential subkey of TOTP_ENCRYPTION_KEY) and never leaves the
// backend.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"golang.org/x/crypto/bcrypt"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/keyring"
)

type UserProvisioner struct {
	db         *pgxpool.Pool
	admin      *AdminClient
	audit      *audit.Service
	secrets    *keyring.Cipher
	clubDomain string // local domain Stalwart serves (e.g. klokkarvikbaatlag.no)
	log        zerolog.Logger

	// locks serialises the slow path of EnsureUserPrincipal per user. Two
	// concurrent calls for one user (a link login and an inbox request)
	// would each set a new Stalwart password and store their own, and the
	// stored one could then be the one Stalwart no longer accepts.
	locks userLocks
}

func NewUserProvisioner(db *pgxpool.Pool, admin *AdminClient, auditSvc *audit.Service, secrets *keyring.Cipher, clubDomain string, log zerolog.Logger) *UserProvisioner {
	return &UserProvisioner{
		db:         db,
		admin:      admin,
		audit:      auditSvc,
		secrets:    secrets,
		clubDomain: clubDomain,
		log:        log.With().Str("component", "user-provisioner").Logger(),
	}
}

// principalSlug derives a stable Stalwart principal name from a
// Brygge user UUID. We don't use the email local-part because (a)
// collisions across clubs are easy and (b) email rebinds shouldn't
// rotate the JMAP id. Format: `bu<12 hex>` — 14 chars, lowercase
// alphanumeric only (Stalwart's principal-name validator is strict
// about non-alphanumerics — verified by probe).
func principalSlug(userID string) string {
	clean := strings.ReplaceAll(strings.ReplaceAll(userID, "-", ""), "_", "")
	if len(clean) > 12 {
		clean = clean[:12]
	}
	return "bu" + strings.ToLower(clean)
}

// EnsureUserPrincipal is idempotent. If the user already has a row
// in user_mail_credentials, returns (slug, nil). Otherwise creates a
// Stalwart principal (or reclaims an orphan with the same slug),
// stores the encrypted password, and writes an audit entry.
//
// Safe to call from a detached goroutine — every step is bounded
// and failures are logged at the call site via the returned error.
func (p *UserProvisioner) EnsureUserPrincipal(ctx context.Context, userID, email string) (slug string, err error) {
	if userID == "" || email == "" {
		return "", errors.New("EnsureUserPrincipal: userID and email required")
	}

	// Fast path: already provisioned.
	if existing, ok, err := p.lookupCredentials(ctx, userID); err != nil {
		return "", fmt.Errorf("lookup credentials: %w", err)
	} else if ok {
		return existing, nil
	}

	unlock, err := p.locks.lock(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("wait for provisioning of the user: %w", err)
	}
	defer unlock()
	// Another call may have provisioned the user while this one waited.
	if existing, ok, err := p.lookupCredentials(ctx, userID); err != nil {
		return "", fmt.Errorf("lookup credentials: %w", err)
	} else if ok {
		return existing, nil
	}

	slug = principalSlug(userID)
	password, err := generateServicePassword()
	if err != nil {
		return "", fmt.Errorf("generate password: %w", err)
	}

	exists, err := p.principalExists(ctx, slug)
	if err != nil {
		return "", fmt.Errorf("check stalwart principal: %w", err)
	}

	if exists {
		if err := p.setSecret(ctx, slug, password); err != nil {
			return "", fmt.Errorf("rotate stalwart secret: %w", err)
		}
		if _, err := p.convergePrincipal(ctx, slug, userID); err != nil {
			p.log.Warn().Err(err).Str("slug", slug).Msg("converge reclaimed principal metadata")
		}
	} else {
		if err := p.createPrincipal(ctx, slug, userID, password); err != nil {
			return "", fmt.Errorf("create stalwart principal: %w", err)
		}
	}

	encrypted, err := p.secrets.Encrypt([]byte(password))
	if err != nil {
		return "", fmt.Errorf("encrypt: %w", err)
	}

	if _, err := p.db.Exec(ctx, `
		INSERT INTO user_mail_credentials (user_id, jmap_user, jmap_password_encrypted)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET
			jmap_user = EXCLUDED.jmap_user,
			jmap_password_encrypted = EXCLUDED.jmap_password_encrypted,
			updated_at = now()
	`, userID, slug, encrypted); err != nil {
		return "", fmt.Errorf("store credentials: %w", err)
	}

	if p.audit != nil {
		p.audit.Log(ctx, audit.Entry{
			Action:     audit.ActionUserMailProvisioned,
			Resource:   "user",
			ResourceID: userID,
			Details:    map[string]any{"jmap_user": slug},
		})
	}
	p.log.Info().Str("user_id", userID).Str("slug", slug).Msg("provisioned stalwart principal")
	return slug, nil
}

// DeleteUserPrincipal removes the Stalwart principal AND the
// credentials row. ON DELETE CASCADE on user_mail_credentials would
// remove the row when the user is deleted, but Stalwart wouldn't
// know about that — so callers must invoke this before the
// credentials row goes. It is idempotent: a principal that is already
// gone is not an error, so a retry after a failure between the two
// deletes finishes the job instead of failing forever.
func (p *UserProvisioner) DeleteUserPrincipal(ctx context.Context, userID string) error {
	slug, ok, err := p.lookupCredentials(ctx, userID)
	if err != nil {
		return fmt.Errorf("lookup credentials: %w", err)
	}
	if !ok {
		return nil // not provisioned, nothing to do
	}

	exists, err := p.principalExists(ctx, slug)
	if err != nil {
		return fmt.Errorf("check stalwart principal: %w", err)
	}
	if exists {
		if err := p.deletePrincipal(ctx, slug); err != nil {
			return fmt.Errorf("delete stalwart principal: %w", err)
		}
	}
	if _, err := p.db.Exec(ctx, `DELETE FROM user_mail_credentials WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("delete credentials row: %w", err)
	}
	if p.audit != nil {
		p.audit.Log(ctx, audit.Entry{
			Action:     audit.ActionUserMailDeprovisioned,
			Resource:   "user",
			ResourceID: userID,
			Details:    map[string]any{"jmap_user": slug},
		})
	}
	p.log.Info().Str("user_id", userID).Str("slug", slug).Msg("deprovisioned stalwart principal")
	return nil
}

// EnsureUserPrincipalByID is EnsureUserPrincipal for a caller that has only
// the user id: it reads the address of the active user. The inbox uses it
// to provision a board member who has no stored credential, for example
// after migration 000146 cleared the pre-BRY-698 ones, without waiting for
// the next link login (a passkey login does not provision).
func (p *UserProvisioner) EnsureUserPrincipalByID(ctx context.Context, userID string) (string, error) {
	var email string
	if err := p.db.QueryRow(ctx,
		`SELECT email FROM users WHERE id = $1 AND deactivated_at IS NULL`, userID,
	).Scan(&email); err != nil {
		return "", fmt.Errorf("load user email: %w", err)
	}
	return p.EnsureUserPrincipal(ctx, userID, email)
}

// Credentials returns the slug + decrypted password for a user, or
// (_, _, false, nil) when no row exists. Used by the DIL-277 read
// path to authenticate JMAP calls as the user.
func (p *UserProvisioner) Credentials(ctx context.Context, userID string) (user, password string, ok bool, err error) {
	var encrypted []byte
	err = p.db.QueryRow(ctx, `
		SELECT jmap_user, jmap_password_encrypted
		FROM user_mail_credentials WHERE user_id = $1
	`, userID).Scan(&user, &encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	plain, _, err := p.secrets.Decrypt(encrypted)
	if err != nil {
		return "", "", false, fmt.Errorf("decrypt: %w", err)
	}
	return user, string(plain), true, nil
}

func (p *UserProvisioner) lookupCredentials(ctx context.Context, userID string) (slug string, ok bool, err error) {
	err = p.db.QueryRow(ctx,
		`SELECT jmap_user FROM user_mail_credentials WHERE user_id = $1`,
		userID,
	).Scan(&slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return slug, true, nil
}

// principalExists hits the admin REST API by slug. We can't reuse
// AdminClient.LookupPrincipal because it expects an email and strips
// the @domain — passing a bare slug works (no @ → returned as-is)
// but the contract is too tight a fit; keep this explicit.
func (p *UserProvisioner) principalExists(ctx context.Context, slug string) (bool, error) {
	id, err := p.admin.LookupPrincipal(ctx, slug)
	if err != nil {
		return false, err
	}
	return id != "", nil
}

func (p *UserProvisioner) createPrincipal(ctx context.Context, slug, userID, password string) error {
	// Stalwart only accepts emails on a domain it serves. The user's
	// real email (e.g. gmail.com) lives in users.email for Brygge
	// auth — Stalwart's principal carries a synthetic local address
	// `<slug>@<club_domain>`. The user authenticates JMAP by `name`
	// (slug) + password; their real email plays no role on the
	// Stalwart side, so it is kept out of the principal entirely.
	//
	// Pre-hash with bcrypt before POSTing (DIL-322). Stalwart's
	// admin REST POST persists `secrets` verbatim — it does NOT
	// auto-hash on principal create, only on later PATCHes. Passing
	// a bcrypt hash explicitly avoids storing the plaintext in
	// Stalwart's RocksDB as well as our encrypted DB row.
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("bcrypt: %w", err)
	}
	synthetic := slug + "@" + p.clubDomain
	body := map[string]any{
		"type":        "individual",
		"name":        slug,
		"emails":      []string{synthetic},
		"secrets":     []string{string(hashed)},
		"description": userPrincipalDescription,
		"urls":        userPrincipalURLs(userID),
		"roles":       []string{"user"},
		"quota":       0,
	}
	return p.admin.doJSON(ctx, "POST", "/api/principal", body, nil)
}

// User principals carry display text in `description` and the
// ownership marker plus a non-PII correlator in `urls`. Stalwart copies
// the description into the account's default JMAP Identity name, so a
// marker there would leak to anyone the account ever mails.
const (
	userPrincipalDescription = "Brygge user"
	managedByUserURN         = "urn:brygge:managed-by:brygge-user"
)

func userPrincipalURLs(userID string) []string {
	return []string{managedByUserURN, "urn:brygge:user:" + userID}
}

// ConvergePrincipalMetadata brings every provisioned user principal's
// description and urls to the current shape. Idempotent: it reads each
// principal and patches only on a difference, so running it at every
// boot costs one GET per user once converged. Per-principal failures
// are logged and skipped.
func (p *UserProvisioner) ConvergePrincipalMetadata(ctx context.Context) {
	rows, err := p.db.Query(ctx, `SELECT user_id::text, jmap_user FROM user_mail_credentials ORDER BY jmap_user`)
	if err != nil {
		p.log.Warn().Err(err).Msg("converge principal metadata: list credentials")
		return
	}
	type cred struct{ userID, slug string }
	var creds []cred
	for rows.Next() {
		var c cred
		if err := rows.Scan(&c.userID, &c.slug); err != nil {
			rows.Close()
			p.log.Warn().Err(err).Msg("converge principal metadata: scan")
			return
		}
		creds = append(creds, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		p.log.Warn().Err(err).Msg("converge principal metadata: rows")
		return
	}

	patched := 0
	for _, c := range creds {
		changed, err := p.convergePrincipal(ctx, c.slug, c.userID)
		if err != nil {
			p.log.Warn().Err(err).Str("slug", c.slug).Msg("converge principal metadata")
			continue
		}
		if changed {
			patched++
		}
	}
	if patched > 0 {
		p.log.Info().Int("patched", patched).Int("principals", len(creds)).Msg("converged user principal metadata")
	}
}

// convergePrincipal sets one user principal's description and urls when
// they differ from the desired values. A principal that no longer
// exists is left alone; EnsureUserPrincipal recreates it on demand.
func (p *UserProvisioner) convergePrincipal(ctx context.Context, slug, userID string) (bool, error) {
	// Stalwart answers an unknown principal with a `notFound` error
	// envelope, which doJSON reports as an error; LookupPrincipal reads
	// that (and 404 / data:null) as absent, so a deleted principal is
	// skipped quietly instead of warning on every boot.
	if exists, err := p.principalExists(ctx, slug); err != nil {
		return false, err
	} else if !exists {
		return false, nil
	}
	var env struct {
		Data *struct {
			Description string   `json:"description"`
			URLs        []string `json:"urls"`
		} `json:"data"`
	}
	if err := p.admin.doJSON(ctx, "GET", "/api/principal/"+slug, nil, &env); err != nil {
		return false, err
	}
	if env.Data == nil {
		return false, nil
	}
	wantURLs := userPrincipalURLs(userID)
	if env.Data.Description == userPrincipalDescription && sameStringSet(env.Data.URLs, wantURLs) {
		return false, nil
	}
	body := []map[string]any{
		{"action": "set", "field": "description", "value": userPrincipalDescription},
		{"action": "set", "field": "urls", "value": wantURLs},
	}
	if err := p.admin.doJSON(ctx, "PATCH", "/api/principal/"+slug, body, nil); err != nil {
		return false, err
	}
	return true, nil
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		if seen[s] == 0 {
			return false
		}
		seen[s]--
	}
	return true
}

func (p *UserProvisioner) setSecret(ctx context.Context, slug, password string) error {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("bcrypt: %w", err)
	}
	body := []map[string]any{
		{"action": "set", "field": "secrets", "value": []string{string(hashed)}},
	}
	return p.admin.doJSON(ctx, "PATCH", "/api/principal/"+slug, body, nil)
}

func (p *UserProvisioner) deletePrincipal(ctx context.Context, slug string) error {
	return p.admin.doJSON(ctx, "DELETE", "/api/principal/"+slug, nil, nil)
}

// generateServicePassword returns a 32-character URL-safe random
// string. Stalwart accepts plaintext over the admin API and stores
// it hashed; the plaintext also lives encrypted-at-rest in our DB
// so the backend can re-present it on JMAP login.
func generateServicePassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// 24 random bytes -> 32 base64 chars (URL-safe, no padding).
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// userLocks is a lock per key that a waiter can leave when its context
// ends. Each held key maps to a channel that is closed on unlock, which
// wakes every waiter to try again; a released key leaves the map, so the
// map holds only keys in use.
type userLocks struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

func (l *userLocks) lock(ctx context.Context, key string) (unlock func(), err error) {
	for {
		l.mu.Lock()
		if l.held == nil {
			l.held = make(map[string]chan struct{})
		}
		released, busy := l.held[key]
		if !busy {
			mine := make(chan struct{})
			l.held[key] = mine
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				delete(l.held, key)
				l.mu.Unlock()
				close(mine)
			}, nil
		}
		l.mu.Unlock()
		select {
		case <-released:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
