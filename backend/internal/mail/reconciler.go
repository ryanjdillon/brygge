package mail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/audit"
)

// MailboxSpec is one entry from /etc/brygge/board-mailboxes.json. The
// schema is shared with terraform.tfvars (board_mailboxes) and with
// the stalwart-mailbox-config systemd unit; keep field names aligned.
type MailboxSpec struct {
	Address       string `json:"address"`
	Role          string `json:"role"`
	DisplayName   string `json:"display_name"`
	Type          string `json:"type"` // "shared" | "list"
	SendAs        bool   `json:"send_as"`
	BccMembers    bool   `json:"bcc_members"`
	RetentionDays *int   `json:"retention_days,omitempty"`
	Managed       *bool  `json:"managed,omitempty"`
	// FromBrandOnly makes outgoing mail from this mailbox use the bare
	// club name as the From/signature name (e.g. "Klokkarvik Båtlag")
	// instead of appending the role label. For the general post@ mailbox.
	FromBrandOnly bool `json:"from_brand_only,omitempty"`
	// ReadOnly limits what role holders can do in the mailbox: the
	// reconciler grants only mayReadItems and maySetSeen, and the inbox
	// handler refuses send, archive and upload. The API sets only $seen.
	// Set on the dmarc-reports@ entry that nix/host.nix adds to the spec
	// (BRY-713); board mailboxes leave it false.
	ReadOnly bool `json:"read_only,omitempty"`
}

// ShareRightsFor returns the rights the reconciler grants each role
// holder on every folder of the mailbox. A ReadOnly mailbox gets
// mayReadItems and maySetSeen. Stalwart 0.15.5 maps maySetSeen to
// Acl::ModifyItems, the same ACL as maySetKeywords
// (crates/jmap-proto/src/object/mailbox.rs:455), so the grant allows
// read plus any keyword or flag change, but no add, move or delete.
// The real limit is the API: authorizeWrite refuses send, archive and
// upload, and mark-read sets only $seen. Users never hold JMAP
// credentials for the mailbox.
func ShareRightsFor(spec MailboxSpec) ShareRights {
	if spec.ReadOnly {
		return ShareRights{MayReadItems: true, MaySetSeen: true}
	}
	return ShareRights{
		MayReadItems:   true,
		MaySetSeen:     true,
		MaySetKeywords: true,
		MayAddItems:    true,
		MayRemoveItems: true,
	}
}

// SenderName is the outward sender name for a shared mailbox: the club
// name as the brand, then the mailbox's role label (e.g. "<club name> –
// Kasserar"), so recipients recognise the club first and the
// function second. The general mailbox (FromBrandOnly, or one with no
// display name) shows the bare club name; clubAbbrev stands in when the
// club name is unset. It is the single source for the From header the
// app sends, the SPA's auto-signature and the name of the mailbox's JMAP
// Identity, so every way of sending from the mailbox shows the same name.
func SenderName(clubName, clubAbbrev string, spec MailboxSpec) string {
	brand := clubName
	if brand == "" {
		brand = clubAbbrev
	}
	switch {
	case brand == "":
		return spec.DisplayName
	case spec.FromBrandOnly || spec.DisplayName == "":
		return brand
	default:
		return brand + " – " + spec.DisplayName
	}
}

func (s MailboxSpec) managed() bool {
	if s.Managed == nil {
		return true
	}
	return *s.Managed
}

// LoadSpec reads the board-mailbox spec from disk. Returns an empty
// slice (not an error) when the file is absent — that's the supported
// "feature disabled" state on dev hosts.
func LoadSpec(path string) ([]MailboxSpec, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path) // #nosec G304 -- path comes from operator-controlled env
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read mailbox spec %s: %w", path, err)
	}
	var specs []MailboxSpec
	if err := json.Unmarshal(b, &specs); err != nil {
		return nil, fmt.Errorf("parse mailbox spec %s: %w", path, err)
	}
	return specs, nil
}

// Reconciler converges per-mailbox sharing in Stalwart with the set
// of users currently holding the mailbox's mapped role. Idempotent:
// `desired_hash == applied_hash` short-circuits the JMAP call.
//
// Mechanism: for each shared principal (e.g. `kasserar@`), the
// reconciler finds its Inbox via JMAP `Mailbox/get` and sets the
// folder's `shareWith` via JMAP `Mailbox/set` so every Brygge user
// currently holding the mapped role gets `mayRead | maySetSeen |
// mayAddItems | mayRemoveItems`. Stalwart 0.15 exposes no admin REST
// surface for ACLs — sharing is RFC 8621 §2.5 only.
type Reconciler struct {
	db        *pgxpool.Pool
	adminJMAP *JMAPClient // admin's own client, used only for Principal/get
	jmapFact  *JMAPFactory
	passwords PrincipalPasswords
	audit     *audit.Service
	spec      []MailboxSpec
	dry       bool
	log       zerolog.Logger

	// Brand inputs for SenderName; must be the same values InboxHandler
	// gets so the Identity name equals the From name the app sends.
	clubName   string
	clubAbbrev string

	indexCache  sync.Mutex
	cachedIndex map[string]string // shared between Reconcile() calls during a ReconcileAll loop
}

// NewReconciler. `dryRun` mirrors the BRYGGE_RECONCILER_DRY_RUN env
// flag and short-circuits the write path so cutovers can be staged.
// `passwords` maps each shared principal's address to its service
// password (set by stalwart-mailbox-config.service); an entry must
// exist for every spec address with `type=shared` before the write
// path can run. `clubSlug`/`clubName` feed SenderName for the Identity
// sync.
func NewReconciler(db *pgxpool.Pool, adminJMAP *JMAPClient, jmapFact *JMAPFactory, passwords PrincipalPasswords, auditSvc *audit.Service, spec []MailboxSpec, clubSlug, clubName string, dryRun bool, log zerolog.Logger) *Reconciler {
	return &Reconciler{
		db:         db,
		adminJMAP:  adminJMAP,
		jmapFact:   jmapFact,
		passwords:  passwords,
		audit:      auditSvc,
		spec:       spec,
		dry:        dryRun,
		log:        log.With().Str("component", "inbox-reconciler").Logger(),
		clubName:   clubName,
		clubAbbrev: strings.ToUpper(clubSlug),
	}
}

// principalIndex builds {name: jmap_id} from admin's JMAP
// Principal/get. We index by `name` (Stalwart's login slug) rather
// than `email` because users carry their real email in users.email
// (e.g. gmail.com) while their Stalwart principal carries a
// synthetic `<slug>@<club_domain>` — see DIL-321 / UserProvisioner.
// computeDesired then resolves email→slug via user_mail_credentials.
func (r *Reconciler) principalIndex(ctx context.Context) (map[string]string, error) {
	adminAccounts, err := r.adminJMAP.SessionAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("admin session: %w", err)
	}
	if len(adminAccounts) == 0 {
		return nil, errors.New("admin JMAP session has no accounts")
	}
	principals, err := r.adminJMAP.ListPrincipals(ctx, adminAccounts[0])
	if err != nil {
		return nil, fmt.Errorf("list principals: %w", err)
	}
	idx := make(map[string]string, len(principals))
	for _, p := range principals {
		if p.Name == "" {
			continue
		}
		idx[strings.ToLower(p.Name)] = p.ID
	}
	return idx, nil
}

// HasMailboxes reports whether anything is configured. Callers should
// skip wiring the cron / role hook when this is false to avoid noisy
// logs on dev hosts.
func (r *Reconciler) HasMailboxes() bool {
	for _, s := range r.spec {
		if s.managed() && strings.EqualFold(s.Type, "shared") {
			return true
		}
	}
	return false
}

// ReconcileAll iterates every managed shared mailbox. Errors on
// individual mailboxes are logged and recorded in mailbox_sync_state
// but do not abort the loop — partial drift recovery is the goal.
//
// The principal index (email→jmap_id) is fetched once and cached on
// the receiver for the duration of this call so per-mailbox
// Reconcile() doesn't repeat the call.
func (r *Reconciler) ReconcileAll(ctx context.Context) {
	idx, err := r.principalIndex(ctx)
	if err != nil {
		r.log.Warn().Err(err).Msg("principal index fetch failed; per-mailbox calls will refetch")
		idx = nil
	}
	r.indexCache.Lock()
	r.cachedIndex = idx
	r.indexCache.Unlock()
	defer func() {
		r.indexCache.Lock()
		r.cachedIndex = nil
		r.indexCache.Unlock()
	}()

	for _, m := range r.spec {
		if !m.managed() || !strings.EqualFold(m.Type, "shared") {
			continue
		}
		if err := r.Reconcile(ctx, m.Address); err != nil {
			r.log.Warn().Err(err).Str("address", m.Address).Msg("reconcile failed")
		}
	}
}

// currentIndex returns the cached principal index for the duration
// of a ReconcileAll loop, or fetches a fresh one for a stand-alone
// Reconcile() call.
func (r *Reconciler) currentIndex(ctx context.Context) (map[string]string, error) {
	r.indexCache.Lock()
	idx := r.cachedIndex
	r.indexCache.Unlock()
	if idx != nil {
		return idx, nil
	}
	return r.principalIndex(ctx)
}

// Reconcile a single address. Idempotent. Returns nil even when the
// JMAP call was skipped due to hash match.
func (r *Reconciler) Reconcile(ctx context.Context, address string) error {
	spec, ok := r.findSpec(address)
	if !ok {
		return fmt.Errorf("no spec for %s", address)
	}
	if !spec.managed() || !strings.EqualFold(spec.Type, "shared") {
		return nil
	}

	idx, err := r.currentIndex(ctx)
	if err != nil {
		return fmt.Errorf("principal index: %w", err)
	}

	desired, err := r.computeDesired(ctx, spec, idx)
	if err != nil {
		return fmt.Errorf("compute desired: %w", err)
	}

	// Authenticate as the principal up front: we need its live folder
	// list both to share every folder — not just the Inbox, otherwise
	// users can't see Sent/Drafts/Archive/Junk/custom folders or the
	// replies that land in Sent — and to fold that folder set into the
	// change hash so a newly created folder triggers a re-share.
	pw := r.passwords.Get(address)
	if pw == "" {
		err := fmt.Errorf("no service password for %s — has stalwart-mailbox-config run?", address)
		_ = r.persistState(ctx, address, "", nil, err)
		r.logACLFailed(ctx, address, err)
		return err
	}
	jmap := r.jmapFact.AsPrincipal(principalName(address), pw)

	ownerID, mailboxIDs, err := r.resolveOwnerMailboxes(ctx, jmap, address)
	if err != nil {
		_ = r.persistState(ctx, address, "", nil, err)
		r.logACLFailed(ctx, address, err)
		return fmt.Errorf("resolve mailboxes: %w", err)
	}

	// Before the hash short-circuit: the Identity name is not part of
	// the ACL hash, so a steady-state mailbox must still get renamed.
	r.syncIdentityName(ctx, jmap, ownerID, spec)

	desiredHash := hashShareTargets(mailboxIDs, desired)

	priorApplied, _, err := r.loadState(ctx, address)
	if err != nil {
		r.log.Warn().Err(err).Str("address", address).Msg("load sync state")
	}

	if priorApplied != "" && priorApplied == desiredHash {
		// No-op: hash check covers the steady state where neither the
		// member set nor the folder set changed since the last apply.
		// Still bump last_synced so operators see liveness.
		return r.persistState(ctx, address, desiredHash, &desiredHash, nil)
	}

	if r.dry {
		r.log.Info().
			Str("address", address).
			Str("desired_hash", desiredHash).
			Str("applied_hash", priorApplied).
			Int("members", len(desired)).
			Int("folders", len(mailboxIDs)).
			Msg("dry-run: would apply ACLs to all folders")
		return r.persistState(ctx, address, desiredHash, &priorApplied, nil)
	}

	for _, mid := range mailboxIDs {
		if err := jmap.SetMailboxShareWith(ctx, ownerID, mid, desired); err != nil {
			_ = r.persistState(ctx, address, desiredHash, &priorApplied, err)
			r.logACLFailed(ctx, address, err)
			return fmt.Errorf("apply share on mailbox %s: %w", mid, err)
		}
	}

	r.logACLChanged(ctx, address, priorApplied, desiredHash, len(desired))
	return r.persistState(ctx, address, desiredHash, &desiredHash, nil)
}

// syncIdentityName renames the mailbox's own JMAP Identities to
// SenderName. Stalwart names an account's default Identity after the
// principal's description, once, so without this a client logged in as
// the shared principal (webmail with its service credentials) sends with
// a stale or bare name. Failures only warn: a wrong sender name must not
// stop the ACL reconcile that gates who can read the mailbox.
func (r *Reconciler) syncIdentityName(ctx context.Context, jmap *JMAPClient, accountID string, spec MailboxSpec) {
	want := SenderName(r.clubName, r.clubAbbrev, spec)
	if want == "" {
		return
	}
	idents, err := jmap.ListIdentities(ctx, accountID)
	if err != nil {
		r.log.Warn().Err(err).Str("address", spec.Address).Msg("identity sync: list identities")
		return
	}
	for _, id := range idents {
		if !strings.EqualFold(id.Email, spec.Address) || id.Name == want {
			continue
		}
		if r.dry {
			r.log.Info().Str("address", spec.Address).Str("identity", id.ID).
				Str("from", id.Name).Str("to", want).Msg("dry-run: would rename identity")
			continue
		}
		if err := jmap.SetIdentityName(ctx, accountID, id.ID, want); err != nil {
			r.log.Warn().Err(err).Str("address", spec.Address).Str("identity", id.ID).
				Msg("identity sync: rename failed")
			continue
		}
		r.log.Info().Str("address", spec.Address).Str("identity", id.ID).
			Str("from", id.Name).Str("to", want).Msg("renamed identity")
	}
}

// resolveOwnerMailboxes returns the principal's JMAP account id (from
// JMAP's session — Stalwart's JMAP IDs are alphabetic and differ from
// the admin REST API's numeric ids) and the ids of every folder in that
// account. Sharing is applied to all of them so Brygge users see the
// same folders (Inbox, Sent, Drafts, Archive, Junk, Trash, plus any
// custom folders) the principal owns — and, critically, the replies
// that land in Sent.
func (r *Reconciler) resolveOwnerMailboxes(ctx context.Context, jmap *JMAPClient, address string) (ownerID string, mailboxIDs []string, err error) {
	accounts, err := jmap.SessionAccounts(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("session: %w", err)
	}
	if len(accounts) == 0 {
		return "", nil, fmt.Errorf("no JMAP account for %s", address)
	}
	// A shared principal sees only its own account in its session.
	ownerID = accounts[0]
	mboxes, err := jmap.ListMailboxes(ctx, ownerID)
	if err != nil {
		return "", nil, err
	}
	ids := make([]string, 0, len(mboxes))
	for _, m := range mboxes {
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return "", nil, fmt.Errorf("no folders found on %s", address)
	}
	return ownerID, ids, nil
}

// OnRoleChanged is called by the user-roles mutation path (insert /
// delete) to trigger a low-latency reconcile of mailboxes affected by
// that user's role set. Runs in a detached goroutine so the HTTP
// handler doesn't block on Stalwart.
func (r *Reconciler) OnRoleChanged(userID string) {
	if !r.HasMailboxes() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// Phase 1 keeps this simple: reconcile every shared mailbox.
		// Mailbox count is O(handful); per-user filtering can land
		// later if it becomes hot.
		_ = userID
		r.ReconcileAll(ctx)
	}()
}

func (r *Reconciler) findSpec(address string) (MailboxSpec, bool) {
	for _, m := range r.spec {
		if strings.EqualFold(m.Address, address) {
			return m, true
		}
	}
	return MailboxSpec{}, false
}

// computeDesired builds the shareWith set for a shared mailbox from
// the current user_roles view: every active user with the mapped
// role AND a provisioned Stalwart principal gets the standard
// reader/contributor rights. Keyed by the receiving user's JMAP
// account ID, resolved by joining user_mail_credentials (which
// holds the Stalwart slug) against the name→jmap_id index.
func (r *Reconciler) computeDesired(ctx context.Context, spec MailboxSpec, idx map[string]string) (map[string]ShareRights, error) {
	// No role means no automatic role-based shares for this mailbox.
	if spec.Role == "" {
		return make(map[string]ShareRights), nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT umc.jmap_user
		FROM users u
		JOIN user_roles ur ON ur.user_id = u.id AND ur.club_id = u.club_id
		JOIN user_mail_credentials umc ON umc.user_id = u.id
		WHERE ur.role = $1::user_role
		  AND u.deactivated_at IS NULL
		GROUP BY umc.jmap_user
		ORDER BY umc.jmap_user
	`, spec.Role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	rights := ShareRightsFor(spec)
	shares := make(map[string]ShareRights)
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		jmapID, ok := idx[strings.ToLower(slug)]
		if !ok || jmapID == "" {
			// User is in our DB but their Stalwart principal
			// vanished — skip silently. The next provisioning
			// pass (lazy on login or eager on role grant) will
			// recreate it; reconciler picks them up next cycle.
			continue
		}
		shares[jmapID] = rights
		// `send_as` is account-level delegation, not a per-mailbox
		// right in RFC 8621. Skipped here; the compose surface
		// (DIL-278) will need to gate it separately.
		_ = spec.SendAs
	}
	return shares, rows.Err()
}

// hashShareTargets fingerprints the full sharing intent — the set of
// folders being shared plus the shareWith map — so the reconciler
// short-circuits when nothing changed and re-applies when either the
// member set OR the folder set changes. The scheme tag also forces a
// one-time re-apply for deployments whose stored hash predates
// all-folder sharing.
func hashShareTargets(mailboxIDs []string, m map[string]ShareRights) string {
	type entry struct {
		ID     string      `json:"id"`
		Rights ShareRights `json:"rights"`
	}
	shares := make([]entry, 0, len(m))
	for id, r := range m {
		shares = append(shares, entry{ID: id, Rights: r})
	}
	sort.Slice(shares, func(i, j int) bool { return shares[i].ID < shares[j].ID })

	ids := append([]string(nil), mailboxIDs...)
	sort.Strings(ids)

	payload := struct {
		Scheme    string   `json:"scheme"`
		Mailboxes []string `json:"mailboxes"`
		Shares    []entry  `json:"shares"`
	}{Scheme: "all-folders-v1", Mailboxes: ids, Shares: shares}
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (r *Reconciler) loadState(ctx context.Context, address string) (applied string, lastSynced *time.Time, err error) {
	var ts *time.Time
	var app *string
	err = r.db.QueryRow(ctx,
		`SELECT applied_hash, last_synced FROM mailbox_sync_state WHERE address = $1`,
		address,
	).Scan(&app, &ts)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if app != nil {
		applied = *app
	}
	return applied, ts, nil
}

func (r *Reconciler) persistState(ctx context.Context, address, desired string, applied *string, applyErr error) error {
	var lastErr *string
	if applyErr != nil {
		s := applyErr.Error()
		lastErr = &s
	}
	_, err := r.db.Exec(ctx, `
		INSERT INTO mailbox_sync_state (address, desired_hash, applied_hash, last_synced, last_error)
		VALUES ($1, $2, $3, now(), $4)
		ON CONFLICT (address) DO UPDATE SET
			desired_hash = EXCLUDED.desired_hash,
			applied_hash = EXCLUDED.applied_hash,
			last_synced  = EXCLUDED.last_synced,
			last_error   = EXCLUDED.last_error
	`, address, desired, applied, lastErr)
	return err
}

func (r *Reconciler) logACLChanged(ctx context.Context, address, before, after string, memberCount int) {
	if r.audit == nil {
		return
	}
	r.audit.Log(ctx, audit.Entry{
		Action:     audit.ActionInboxACLChanged,
		Resource:   "mailbox",
		ResourceID: address,
		Details: map[string]any{
			"before_hash":  before,
			"after_hash":   after,
			"member_count": memberCount,
		},
	})
}

func (r *Reconciler) logACLFailed(ctx context.Context, address string, err error) {
	if r.audit == nil {
		return
	}
	r.audit.Log(ctx, audit.Entry{
		Action:     audit.ActionInboxACLSyncFailed,
		Resource:   "mailbox",
		ResourceID: address,
		Details:    map[string]any{"error": err.Error()},
	})
}
