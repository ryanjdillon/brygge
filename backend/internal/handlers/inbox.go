package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/audit"
	// Aliased: the legacy broadcast handler in this package declares a
	// type named `broadcast`, which would shadow the package name.
	bcast "github.com/brygge-klubb/brygge/internal/broadcast"
	"github.com/brygge-klubb/brygge/internal/keyring"
	"github.com/brygge-klubb/brygge/internal/mail"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/unsubscribe"
)

// InboxHandler exposes the read-only surface for the role-gated
// shared inbox (DIL-277). Each request authenticates to JMAP AS THE
// LOGGED-IN USER using credentials provisioned by DIL-321 — admin
// Basic auth wouldn't work because Stalwart's JMAP session only
// exposes the authenticated principal's own account plus accounts
// the user has been granted shareWith on. The user's session
// surfaces both their own mailbox AND the shared board mailbox via
// the same `accounts` map.
type InboxHandler struct {
	db          *pgxpool.Pool
	jmapFact    *mail.JMAPFactory
	provisioner userCredentials // nil without the per-user mail stack
	adminUser   string
	adminPass   string
	passwords   mail.PrincipalPasswords // shared-principal service passwords (DIL-278 send path)
	clubAbbrev  string                  // uppercased club slug, e.g. "KBL" — fallback brand when clubName is unset
	clubName    string                  // human-readable club name, e.g. "Klokkarvik Båtlag" — brand in From names
	audit       *audit.Service
	spec        []mail.MailboxSpec
	log         zerolog.Logger

	// frontendURL + unsubscribeSecret build per-recipient RFC 8058
	// List-Unsubscribe links on bulk broadcast mail (BRY-61).
	frontendURL    string
	unsubscribeMAC *keyring.MAC

	// broadcasts persists bulk (group/BCC) sends as a parent row plus
	// one pending delivery per recipient; the worker drains them.
	broadcasts *bcast.Store
	// kickWorker, when set by the worker wiring, nudges the delivery
	// worker to process a freshly-enqueued broadcast without waiting for
	// its next tick. nil until wired (BRY-164).
	kickWorker func()

	// onProvisioned runs after userJMAP provisions a user (the
	// reconciler's role hook); nil until wired.
	onProvisioned func(userID string)

	// Cache: shared-mailbox address → JMAP account ID (e.g.
	// "kasserar@..." → "i"). Populated lazily on first lookup. The
	// JMAP id is stable across Stalwart restarts for an existing
	// principal, so this cache lives for the process lifetime.
	mu        sync.RWMutex
	sharedIDs map[string]string

	// Cache: shared-mailbox address → resolved send ids (account /
	// Drafts / Sent / identity). Same stability assumption as
	// sharedIDs; avoids re-resolving once per recipient on a bulk send.
	sendMu      sync.RWMutex
	sendTargets map[string]sendTarget
}

func NewInboxHandler(db *pgxpool.Pool, jmapFact *mail.JMAPFactory, provisioner *mail.UserProvisioner, adminUser, adminPass string, passwords mail.PrincipalPasswords, clubSlug, clubName string, auditSvc *audit.Service, spec []mail.MailboxSpec, frontendURL string, unsubscribeMAC *keyring.MAC, log zerolog.Logger) *InboxHandler {
	h := &InboxHandler{
		db:             db,
		jmapFact:       jmapFact,
		adminUser:      adminUser,
		adminPass:      adminPass,
		passwords:      passwords,
		clubAbbrev:     strings.ToUpper(clubSlug),
		clubName:       clubName,
		audit:          auditSvc,
		spec:           spec,
		frontendURL:    frontendURL,
		unsubscribeMAC: unsubscribeMAC,
		log:            log.With().Str("handler", "inbox").Logger(),
		broadcasts:     bcast.NewStore(db),
		sharedIDs:      make(map[string]string),
		sendTargets:    make(map[string]sendTarget),
	}
	// A nil *mail.UserProvisioner must stay a nil interface.
	if provisioner != nil {
		h.provisioner = provisioner
	}
	return h
}

// SetBroadcastKick wires the delivery-worker nudge so an enqueued bulk
// send starts draining immediately instead of on the next worker tick.
func (h *InboxHandler) SetBroadcastKick(kick func()) {
	h.kickWorker = kick
}

// MailboxView is the projection returned by GET /mailboxes. Only the
// fields the SPA needs — JMAP IDs stay server-side.
type MailboxView struct {
	Address     string `json:"address"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
	// FromName is the outward sender/signature name (brand-first, e.g.
	// "Klokkarvik Båtlag – Kasserar"); display_name stays the short
	// sidebar label.
	FromName  string `json:"from_name"`
	Unread    int    `json:"unread"`
	Total     int    `json:"total"`
	CanSendAs bool   `json:"can_send_as"`
	// ReadOnly mailboxes (dmarc-reports@, BRY-713) can be read and marked
	// read only; the SPA hides reply, archive and compose for them.
	ReadOnly bool `json:"read_only"`
}

// HandleListMailboxes returns mailboxes the caller can read, with
// unread counts. Empty list (not 403) is the right answer for a user
// with no board mailbox role — the SPA hides the sidebar entry in
// that case.
func (h *InboxHandler) HandleListMailboxes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}

	userJMAP, err := h.userJMAP(ctx, claims.UserID)
	if err != nil {
		// User has no Stalwart principal yet — they can still see
		// the empty list; sidebar entry gates on roles only.
		h.log.Debug().Err(err).Str("user_id", claims.UserID).Msg("no user JMAP credentials")
		JSON(w, http.StatusOK, map[string]any{"mailboxes": []MailboxView{}})
		return
	}

	views := make([]MailboxView, 0)
	for _, s := range h.spec {
		if !strings.EqualFold(s.Type, "shared") {
			continue
		}
		if !hasInboxRole(claims.Roles, s.Role) {
			continue
		}
		mv := MailboxView{
			Address:     s.Address,
			Role:        s.Role,
			DisplayName: s.DisplayName,
			FromName:    h.fromName(s),
			CanSendAs:   s.SendAs && !s.ReadOnly,
			ReadOnly:    s.ReadOnly,
		}
		if total, unread, err := h.mailboxCounts(ctx, userJMAP, s.Address); err == nil {
			mv.Total = total
			mv.Unread = unread
		} else {
			h.log.Debug().Err(err).Str("address", s.Address).Msg("mailbox counts unavailable")
		}
		views = append(views, mv)
	}
	JSON(w, http.StatusOK, map[string]any{"mailboxes": views})
}

// HandleListThreads paginates the thread list for a shared mailbox.
//
//	GET /inbox/:address/threads?cursor=&q=&limit=
func (h *InboxHandler) HandleListThreads(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorize(w, r)
	if !ok {
		return
	}
	claims := middleware.GetClaims(ctx)
	userJMAP, err := h.userJMAP(ctx, claims.UserID)
	if err != nil {
		Error(w, http.StatusForbidden, "user not provisioned for mail")
		return
	}

	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit < 1 || limit > 200 {
		limit = 50
	}
	cursor, _ := strconv.Atoi(q.Get("cursor"))
	if cursor < 0 {
		cursor = 0
	}
	text := strings.TrimSpace(q.Get("q"))
	folder := strings.TrimSpace(q.Get("folder"))

	accountID, folderID, err := h.resolveFolder(ctx, userJMAP, spec.Address, folder)
	if err != nil {
		h.log.Warn().Err(err).Str("address", spec.Address).Str("folder", folder).Msg("folder resolve failed")
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}

	ids, total, err := userJMAP.QueryEmails(ctx, accountID, folderID, text, cursor, limit)
	if err != nil {
		h.log.Warn().Err(err).Msg("Email/query failed")
		Error(w, http.StatusBadGateway, "mail backend error")
		return
	}
	summaries, err := userJMAP.GetEmailSummaries(ctx, accountID, ids)
	if err != nil {
		h.log.Warn().Err(err).Msg("Email/get failed")
		Error(w, http.StatusBadGateway, "mail backend error")
		return
	}

	type threadRow struct {
		ThreadID   string              `json:"thread_id"`
		Subject    string              `json:"subject"`
		From       []mail.EmailAddress `json:"from"`
		Preview    string              `json:"preview"`
		ReceivedAt string              `json:"received_at"`
		Unread     bool                `json:"unread"`
		HasAttach  bool                `json:"has_attachment"`
	}
	threads := make([]threadRow, 0, len(summaries))
	byThread := map[string]int{}
	for _, s := range summaries {
		_, seen := s.Keywords["$seen"]
		row := threadRow{
			ThreadID:   s.ThreadID,
			Subject:    s.Subject,
			From:       s.From,
			Preview:    s.Preview,
			ReceivedAt: s.ReceivedAt,
			Unread:     !seen,
			HasAttach:  s.HasAttach,
		}
		if idx, ok := byThread[s.ThreadID]; ok {
			threads[idx].Unread = threads[idx].Unread || row.Unread
			continue
		}
		byThread[s.ThreadID] = len(threads)
		threads = append(threads, row)
	}

	JSON(w, http.StatusOK, map[string]any{
		"threads":     threads,
		"total":       total,
		"next_cursor": cursor + len(ids),
	})
}

// HandleGetThread returns the full message list for a single thread.
//
//	GET /inbox/:address/threads/:thread_id
func (h *InboxHandler) HandleGetThread(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorize(w, r)
	if !ok {
		return
	}
	claims := middleware.GetClaims(ctx)
	userJMAP, err := h.userJMAP(ctx, claims.UserID)
	if err != nil {
		Error(w, http.StatusForbidden, "user not provisioned for mail")
		return
	}
	threadID := chi.URLParam(r, "thread_id")
	if threadID == "" {
		Error(w, http.StatusBadRequest, "thread_id required")
		return
	}

	accountID, err := h.sharedAccountID(ctx, spec.Address)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}
	ids, err := userJMAP.GetThreadEmailIDs(ctx, accountID, threadID)
	if err != nil {
		Error(w, http.StatusNotFound, "thread not found")
		return
	}
	emails, err := userJMAP.GetEmailsFull(ctx, accountID, ids)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend error")
		return
	}

	h.auditMailboxAction(ctx, audit.ActionInboxThreadViewed, spec.Address, threadID)
	JSON(w, http.StatusOK, map[string]any{
		"thread_id": threadID,
		"emails":    emails,
	})
}

// HandleMarkRead toggles $seen on every email in a thread.
//
//	POST /inbox/:address/threads/:thread_id/mark_read?read=true|false
func (h *InboxHandler) HandleMarkRead(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorize(w, r)
	if !ok {
		return
	}
	claims := middleware.GetClaims(ctx)
	userJMAP, err := h.userJMAP(ctx, claims.UserID)
	if err != nil {
		Error(w, http.StatusForbidden, "user not provisioned for mail")
		return
	}
	threadID := chi.URLParam(r, "thread_id")
	read := r.URL.Query().Get("read") != "false"

	accountID, err := h.sharedAccountID(ctx, spec.Address)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}
	n, err := userJMAP.SetKeywordOnThread(ctx, accountID, threadID, "$seen", read)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend error")
		return
	}
	h.auditMailboxAction(ctx, audit.ActionInboxMarkRead, spec.Address, threadID)
	JSON(w, http.StatusOK, map[string]any{"updated": n, "read": read})
}

// HandleArchiveThread moves a thread from Inbox to Archive.
func (h *InboxHandler) HandleArchiveThread(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorizeWrite(w, r)
	if !ok {
		return
	}
	claims := middleware.GetClaims(ctx)
	userJMAP, err := h.userJMAP(ctx, claims.UserID)
	if err != nil {
		Error(w, http.StatusForbidden, "user not provisioned for mail")
		return
	}
	threadID := chi.URLParam(r, "thread_id")

	accountID, archiveID, err := h.resolveArchive(ctx, userJMAP, spec.Address)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}
	n, err := userJMAP.MoveThreadToMailbox(ctx, accountID, threadID, archiveID)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend error")
		return
	}
	h.auditMailboxAction(ctx, audit.ActionInboxThreadArchived, spec.Address, threadID)
	JSON(w, http.StatusOK, map[string]any{"moved": n})
}

// folderSortRank orders folders for the left-pane tree: Inbox first,
// then the standard system folders in a familiar order, then any custom
// folders (rank 99) sorted alphabetically by the caller.
func folderSortRank(role string) int {
	switch strings.ToLower(role) {
	case "inbox":
		return 0
	case "archive":
		return 1
	case "sent":
		return 2
	case "drafts":
		return 3
	case "junk":
		return 4
	case "trash":
		return 5
	default:
		return 99
	}
}

// HandleListFolders returns the folders that actually exist on a shared
// mailbox (BRY-190), id-less: just name, role, and per-folder unread/
// total thread counts. The client passes a folder's role (or name) back
// as the `folder` param on the threads endpoint to list that folder.
//
//	GET /inbox/:address/folders
func (h *InboxHandler) HandleListFolders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorize(w, r)
	if !ok {
		return
	}
	claims := middleware.GetClaims(ctx)
	userJMAP, err := h.userJMAP(ctx, claims.UserID)
	if err != nil {
		Error(w, http.StatusForbidden, "user not provisioned for mail")
		return
	}
	accountID, err := h.sharedAccountID(ctx, spec.Address)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}
	mboxes, err := userJMAP.ListMailboxes(ctx, accountID)
	if err != nil {
		h.log.Warn().Err(err).Str("address", spec.Address).Msg("list folders failed")
		Error(w, http.StatusBadGateway, "mail backend error")
		return
	}

	type folderRow struct {
		Name   string `json:"name"`
		Role   string `json:"role"`
		Unread int    `json:"unread"`
		Total  int    `json:"total"`
	}
	folders := make([]folderRow, 0, len(mboxes))
	for _, m := range mboxes {
		folders = append(folders, folderRow{
			Name:   m.Name,
			Role:   m.Role,
			Unread: m.UnreadThreads,
			Total:  m.TotalThreads,
		})
	}
	sort.SliceStable(folders, func(i, j int) bool {
		ri, rj := folderSortRank(folders[i].Role), folderSortRank(folders[j].Role)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(folders[i].Name) < strings.ToLower(folders[j].Name)
	})

	JSON(w, http.StatusOK, map[string]any{"folders": folders})
}

// sendAttachment is the attachment reference included in a send payload.
type sendAttachment struct {
	BlobID string `json:"blobId"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
}

// sendInlineImage is an image embedded inline in the HTML body, referenced via cid:.
type sendInlineImage struct {
	CID    string `json:"cid"`
	BlobID string `json:"blob_id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
}

// SendRequest is the SPA-facing payload for POST /:address/send.
type SendRequest struct {
	To           []emailAddr       `json:"to"`
	Cc           []emailAddr       `json:"cc,omitempty"`
	Bcc          []emailAddr       `json:"bcc,omitempty"`        // individually addressed BCC (compose UI)
	BccGroups    []string          `json:"bcc_groups,omitempty"` // named groups expanded server-side
	Subject      string            `json:"subject"`
	BodyText     string            `json:"body_text"`
	BodyHTML     string            `json:"body_html,omitempty"`
	InReplyTo    string            `json:"in_reply_to,omitempty"`
	Attachments  []sendAttachment  `json:"attachments,omitempty"`
	InlineImages []sendInlineImage `json:"inline_images,omitempty"`
}

type emailAddr struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// HandleSend composes and submits a message AS the shared principal.
// Auth: caller must hold the address's mapped role (authorize()) AND
// have re-verified TOTP within the last 10 minutes (RequireFreshTOTP,
// applied at the route level). Backend authenticates JMAP as the
// shared principal using the service password from the password map.
//
//	POST /inbox/:address/send
func (h *InboxHandler) HandleSend(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorizeWrite(w, r)
	if !ok {
		return
	}
	claims := middleware.GetClaims(ctx)

	var req SendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.To) == 0 && len(req.Bcc) == 0 && len(req.BccGroups) == 0 {
		Error(w, http.StatusBadRequest, "at least one recipient required")
		return
	}
	if strings.TrimSpace(req.Subject) == "" && strings.TrimSpace(req.BodyText) == "" && strings.TrimSpace(req.BodyHTML) == "" {
		Error(w, http.StatusBadRequest, "subject or body required")
		return
	}

	// Send-path fork (BRY-163): a plain To/Cc message goes out as a
	// single standard email; any BCC, named group, or auto-bcc-members
	// fans out into individual, throttled, tracked deliveries via the
	// broadcast queue, so the mail lands in each recipient's priority
	// inbox (not "Other") and every send is recorded.
	if isBulkSend(req, spec) {
		h.handleBulkSend(w, r, spec, req)
		return
	}

	sendReq := mail.SendEmailRequest{
		To:              toMailAddrs(req.To),
		Cc:              toMailAddrs(req.Cc),
		Subject:         req.Subject,
		BodyText:        req.BodyText,
		BodyHTML:        req.BodyHTML,
		InReplyTo:       req.InReplyTo,
		ActorID:         claims.UserID,
		AttachBodyParts: buildAttachBodyParts(req),
	}
	if req.InReplyTo != "" {
		sendReq.References = []string{req.InReplyTo}
	}

	emailID, messageID, err := h.sendAsPrincipal(ctx, spec, sendReq)
	if err != nil {
		if errors.Is(err, errSendNotConfigured) {
			h.log.Error().Str("address", spec.Address).Msg("no service password for shared principal — send disabled")
			Error(w, http.StatusServiceUnavailable, "mail backend not configured for sending")
			return
		}
		// Stalwart-side error detail stays in journald (Warn line
		// just below). The 502 response carries only a generic
		// message — the user can't act on JMAP internals, and the
		// browser console log + server log together give us the
		// diagnostic chain when needed.
		h.log.Warn().Err(err).Str("address", spec.Address).Msg("send failed")
		Error(w, http.StatusBadGateway, "send failed")
		return
	}

	h.audit.Log(ctx, audit.Entry{
		ClubID:     strPtrIfSet(claims.ClubID),
		ActorID:    strPtrIfSet(claims.UserID),
		Action:     audit.ActionInboxMessageSent,
		Resource:   "mailbox_thread",
		ResourceID: spec.Address + "/" + emailID,
		Details: map[string]any{
			"target_address":   spec.Address,
			"recipient_count":  len(req.To) + len(req.Cc),
			"in_reply_to":      req.InReplyTo,
			"message_id":       messageID,
			"attachment_count": len(req.Attachments),
		},
	})

	JSON(w, http.StatusOK, map[string]any{
		"email_id":   emailID,
		"message_id": messageID,
	})
}

// isBulkSend decides the send-path fork: a plain To/Cc message is a single
// standard email; any BCC, named group, or a mailbox configured to
// auto-bcc its members makes it a tracked, fanned-out bulk send.
func isBulkSend(req SendRequest, spec mail.MailboxSpec) bool {
	// A threaded reply is always a direct, one-to-one send: it carries an
	// In-Reply-To and must land in the original thread. Routing it through
	// the bulk path would drop the threading reference and fan the reply out
	// to every role member (the spec.BccMembers auto-bcc), so a reply from a
	// bcc_members mailbox must stay on the single-send path.
	if req.InReplyTo != "" {
		return false
	}
	return len(req.Bcc) > 0 || len(req.BccGroups) > 0 || spec.BccMembers
}

var errUnknownGroup = inboxFolderErr("unknown bcc_group")

// handleBulkSend resolves every addressee of a group/BCC send, enqueues a
// broadcast plus one pending delivery per recipient, and returns 202
// Accepted. The background delivery worker (BRY-164) performs the actual
// per-recipient, throttled sends; nothing is sent inline here.
func (h *InboxHandler) handleBulkSend(w http.ResponseWriter, r *http.Request, spec mail.MailboxSpec, req SendRequest) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)

	// Fail fast if this mailbox can't send — otherwise we'd queue work
	// that can never drain.
	if h.passwords.Get(spec.Address) == "" {
		h.log.Error().Str("address", spec.Address).Msg("no service password for shared principal — send disabled")
		Error(w, http.StatusServiceUnavailable, "mail backend not configured for sending")
		return
	}

	recipients, summary, err := h.resolveBulkRecipients(ctx, spec, req, claims.ClubID)
	if err != nil {
		if errors.Is(err, errUnknownGroup) {
			Error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.log.Warn().Err(err).Str("address", spec.Address).Msg("resolve bulk recipients failed")
		Error(w, http.StatusBadGateway, "recipient lookup failed")
		return
	}
	if len(recipients) == 0 {
		Error(w, http.StatusBadRequest, "no recipients resolved")
		return
	}

	id, err := h.broadcasts.Enqueue(ctx, bcast.New{
		ClubID:        claims.ClubID,
		SentBy:        claims.UserID,
		SourceAddress: spec.Address,
		Subject:       req.Subject,
		BodyText:      req.BodyText,
		BodyHTML:      req.BodyHTML,
		Recipients:    summary,
		Attachments:   buildAttachBodyParts(req),
	}, recipients)
	if err != nil {
		h.log.Error().Err(err).Str("address", spec.Address).Msg("enqueue broadcast failed")
		Error(w, http.StatusInternalServerError, "could not queue broadcast")
		return
	}

	h.audit.Log(ctx, audit.Entry{
		ClubID:     strPtrIfSet(claims.ClubID),
		ActorID:    strPtrIfSet(claims.UserID),
		Action:     audit.ActionInboxMessageSent,
		Resource:   "broadcast",
		ResourceID: id,
		Details: map[string]any{
			"target_address":  spec.Address,
			"recipient_count": len(recipients),
			"recipients":      summary,
			"bcc_groups":      req.BccGroups,
			"bcc_members":     spec.BccMembers,
		},
	})

	if h.kickWorker != nil {
		h.kickWorker()
	}

	JSON(w, http.StatusAccepted, map[string]any{
		"broadcast_id":    id,
		"recipient_count": len(recipients),
	})
}

// resolveBulkRecipients expands every addressee of a bulk send — explicit
// To/Cc/Bcc plus named groups plus auto-bcc-members — into a deduplicated
// recipient list (preferring entries that map to a known member) and a
// human-readable summary label for the broadcast row.
func (h *InboxHandler) resolveBulkRecipients(ctx context.Context, spec mail.MailboxSpec, req SendRequest, clubID string) ([]bcast.Recipient, string, error) { //nolint:gocognit,cyclop // one branch per recipient selector; split tracked in BRY-424
	var out []bcast.Recipient
	seen := map[string]int{} // lowercase email → index in out
	add := func(rec bcast.Recipient) {
		if rec.Email == "" {
			return
		}
		key := strings.ToLower(rec.Email)
		if idx, ok := seen[key]; ok {
			// Prefer a member-mapped entry over an ad-hoc one.
			if out[idx].UserID == nil && rec.UserID != nil {
				out[idx].UserID = rec.UserID
			}
			return
		}
		seen[key] = len(out)
		out = append(out, rec)
	}

	// Explicit addressees from the compose UI carry no member mapping.
	for _, a := range req.To {
		add(bcast.Recipient{Email: a.Email})
	}
	for _, a := range req.Cc {
		add(bcast.Recipient{Email: a.Email})
	}
	for _, a := range req.Bcc {
		add(bcast.Recipient{Email: a.Email})
	}

	if spec.BccMembers {
		members, err := h.roleMembers(ctx, spec.Role, clubID)
		if err != nil {
			return nil, "", fmt.Errorf("bcc_members lookup: %w", err)
		}
		for _, m := range members {
			add(m)
		}
	}

	validGroups := map[string]bool{
		"all": true, "members": true, "board": true,
		"slip_holders": true, "waiting_list": true,
	}
	roleMap := map[string]string{
		"members": "member", "board": "board", "slip_holders": "slip_holder",
	}
	for _, g := range req.BccGroups {
		if !validGroups[g] {
			return nil, "", fmt.Errorf("%w: %s", errUnknownGroup, g)
		}
		var members []bcast.Recipient
		var err error
		switch g {
		case "waiting_list":
			members, err = h.waitingListMembers(ctx, clubID)
		case "all":
			for _, role := range []string{"member", "board", "slip_holder"} {
				rm, rerr := h.roleMembers(ctx, role, clubID)
				if rerr != nil {
					return nil, "", fmt.Errorf("all-group %s lookup: %w", role, rerr)
				}
				members = append(members, rm...)
			}
		default:
			members, err = h.roleMembers(ctx, roleMap[g], clubID)
		}
		if err != nil {
			return nil, "", fmt.Errorf("group %s lookup: %w", g, err)
		}
		for _, m := range members {
			add(m)
		}
	}

	return out, bulkSummary(spec, req), nil
}

// buildAttachBodyParts builds the JMAP attach body parts for a send,
// merging file attachments (disposition attachment) and inline images
// (disposition inline, referenced by cid in the HTML body). Shared by the
// single-send path and the bulk enqueue so both carry the same parts.
func buildAttachBodyParts(req SendRequest) []map[string]any {
	var parts []map[string]any
	for _, att := range req.Attachments {
		parts = append(parts, map[string]any{
			"blobId":      att.BlobID,
			"type":        att.Type,
			"name":        att.Name,
			"disposition": "attachment",
		})
	}
	for _, img := range req.InlineImages {
		parts = append(parts, map[string]any{
			"blobId":      img.BlobID,
			"type":        img.Type,
			"name":        img.Name,
			"disposition": "inline",
			"cid":         img.CID,
		})
	}
	return parts
}

// bulkSummary builds the human-readable recipient label stored on the
// broadcast row (e.g. "members, board, 2 individual").
func bulkSummary(spec mail.MailboxSpec, req SendRequest) string {
	var parts []string
	parts = append(parts, req.BccGroups...)
	if spec.BccMembers {
		parts = append(parts, spec.Role+" (auto)")
	}
	if n := len(req.To) + len(req.Cc) + len(req.Bcc); n > 0 {
		parts = append(parts, fmt.Sprintf("%d individual", n))
	}
	if len(parts) == 0 {
		return "recipients"
	}
	return strings.Join(parts, ", ")
}

// roleMembers returns club members holding role as broadcast recipients
// (deduped by user). Skips users without a usable email and those who have
// opted out of the 'broadcast' category in their notification settings
// (BRY-61) — a missing preference row means opted in.
func (h *InboxHandler) roleMembers(ctx context.Context, role, clubID string) ([]bcast.Recipient, error) {
	rows, err := h.db.Query(ctx, `
		SELECT u.id, u.email
		FROM users u
		JOIN user_roles ur ON ur.user_id = u.id AND ur.club_id = u.club_id
		LEFT JOIN communication_preferences cp
		  ON cp.user_id = u.id AND cp.club_id = u.club_id AND cp.category = 'broadcast'
		WHERE ur.role = $1::user_role AND u.club_id = $2
		  AND u.deactivated_at IS NULL
		  AND u.email IS NOT NULL AND u.email <> ''
		  AND (cp.email_enabled IS NULL OR cp.email_enabled = true)
		GROUP BY u.id, u.email`, role, clubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bcast.Recipient
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		uid := id
		out = append(out, bcast.Recipient{UserID: &uid, Email: email})
	}
	return out, rows.Err()
}

// waitingListMembers returns active waiting-list users as broadcast
// recipients.
func (h *InboxHandler) waitingListMembers(ctx context.Context, clubID string) ([]bcast.Recipient, error) {
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT u.id, u.email
		FROM waiting_list_entries wle
		JOIN users u ON u.id = wle.user_id
		LEFT JOIN communication_preferences cp
		  ON cp.user_id = u.id AND cp.club_id = wle.club_id AND cp.category = 'broadcast'
		WHERE wle.club_id = $1
		  AND wle.status NOT IN ('offered_accepted', 'cancelled')
		  AND u.deactivated_at IS NULL
		  AND u.email IS NOT NULL AND u.email <> ''
		  AND (cp.email_enabled IS NULL OR cp.email_enabled = true)`, clubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bcast.Recipient
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		uid := id
		out = append(out, bcast.Recipient{UserID: &uid, Email: email})
	}
	return out, rows.Err()
}

func toMailAddrs(in []emailAddr) []mail.EmailAddress {
	out := make([]mail.EmailAddress, 0, len(in))
	for _, a := range in {
		out = append(out, mail.EmailAddress{Name: a.Name, Email: a.Email})
	}
	return out
}

func principalLocalPart(addr string) string {
	if i := strings.IndexByte(addr, '@'); i >= 0 {
		return addr[:i]
	}
	return addr
}

func strPtrIfSet(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// resolveIdentity finds the JMAP Identity id for the From address.
// Stalwart 0.15 auto-creates a default identity per principal —
// we prefer the one whose email matches `address` and fall back to
// the first available if no exact match exists.
func (h *InboxHandler) resolveIdentity(ctx context.Context, jmap *mail.JMAPClient, accountID, address string) (string, error) {
	identities, err := jmap.ListIdentities(ctx, accountID)
	if err != nil {
		return "", err
	}
	if len(identities) == 0 {
		return "", fmt.Errorf("no JMAP identities for %s", address)
	}
	for _, i := range identities {
		if strings.EqualFold(i.Email, address) {
			return i.ID, nil
		}
	}
	return identities[0].ID, nil
}

// sendTarget holds the resolved JMAP ids needed to submit as a shared
// principal. Cached per address for the process lifetime — Stalwart 0.15
// keeps these ids stable, and a bulk send must not re-resolve them once
// per recipient.
type sendTarget struct {
	accountID  string
	draftsID   string
	sentID     string
	identityID string
}

// errSendNotConfigured signals that a shared mailbox has no service
// password, so sending as it is disabled (mapped to 503 by callers).
var errSendNotConfigured = inboxFolderErr("mail backend not configured for sending")

// errReadOnlyMailbox signals a send as a ReadOnly mailbox (dmarc-reports@,
// BRY-713). HandleSend refuses it first with 403; this guards the bulk
// delivery worker, which reaches sendAsPrincipal without the handler.
var errReadOnlyMailbox = inboxFolderErr("mailbox is read-only")

// resolveSendTarget returns a JMAP client authenticated as the shared
// principal for spec plus its account / Drafts / Sent / identity ids,
// resolving (and caching) them on first use.
func (h *InboxHandler) resolveSendTarget(ctx context.Context, spec mail.MailboxSpec) (sendTarget, *mail.JMAPClient, error) {
	pw := h.passwords.Get(spec.Address)
	if pw == "" {
		return sendTarget{}, nil, errSendNotConfigured
	}
	jmap := h.jmapFact.AsPrincipal(principalLocalPart(spec.Address), pw)

	key := strings.ToLower(spec.Address)
	h.sendMu.RLock()
	t, ok := h.sendTargets[key]
	h.sendMu.RUnlock()
	if ok {
		return t, jmap, nil
	}

	accountID, draftsID, sentID, err := h.resolveSendMailboxes(ctx, jmap)
	if err != nil {
		return sendTarget{}, nil, fmt.Errorf("resolve send mailboxes: %w", err)
	}
	identityID, err := h.resolveIdentity(ctx, jmap, accountID, spec.Address)
	if err != nil {
		return sendTarget{}, nil, fmt.Errorf("resolve identity: %w", err)
	}

	t = sendTarget{accountID: accountID, draftsID: draftsID, sentID: sentID, identityID: identityID}
	h.sendMu.Lock()
	h.sendTargets[key] = t
	h.sendMu.Unlock()
	return t, jmap, nil
}

// fromName is mail.SenderName with this handler's club values; the
// reconciler syncs the mailbox's JMAP Identity to the same name.
func (h *InboxHandler) fromName(spec mail.MailboxSpec) string {
	return mail.SenderName(h.clubName, h.clubAbbrev, spec)
}

// sendAsPrincipal submits one message as the shared principal for spec.
// It fills the From name (mail.SenderName, e.g. "<club name> –
// Kasserar") and Reply-To from spec, then submits via JMAP. Shared by
// the interactive single-send path (HandleSend) and the bulk delivery
// worker, so the From/identity logic lives in exactly one place.
func (h *InboxHandler) sendAsPrincipal(ctx context.Context, spec mail.MailboxSpec, req mail.SendEmailRequest) (emailID, messageID string, err error) {
	if spec.ReadOnly {
		return "", "", errReadOnlyMailbox
	}
	req.FromAddress = spec.Address
	req.FromName = h.fromName(spec)
	req.ReplyTo = spec.Address

	t, jmap, err := h.resolveSendTarget(ctx, spec)
	if err != nil {
		return "", "", err
	}
	return jmap.SendEmail(ctx, t.accountID, t.identityID, t.draftsID, t.sentID, req)
}

// SendBroadcast implements broadcast.MessageSender: it delivers one
// message to a single recipient as the shared principal for sourceAddress.
// The delivery worker calls this once per recipient (individual sends, no
// BCC) so each lands in the recipient's priority inbox.
func (h *InboxHandler) SendBroadcast(ctx context.Context, sourceAddress string, msg bcast.OutgoingMessage) error {
	spec, ok := h.specByAddress(sourceAddress)
	if !ok {
		return fmt.Errorf("no shared mailbox spec for %s", sourceAddress)
	}
	sendReq := mail.SendEmailRequest{
		To:              []mail.EmailAddress{{Email: msg.To}},
		Subject:         msg.Subject,
		BodyText:        msg.BodyText,
		BodyHTML:        msg.BodyHTML,
		AttachBodyParts: msg.AttachBodyParts,
		UnsubscribeURL:  h.unsubscribeURL(msg.UserID),
	}
	_, _, err := h.sendAsPrincipal(ctx, spec, sendReq)
	return err
}

// unsubscribeURL builds the RFC 8058 one-click List-Unsubscribe URL for a
// member recipient — a signed token (no DB lookup) the public
// /api/v1/unsubscribe endpoint verifies. Returns "" for ad-hoc recipients
// (no member id) or when unsubscribe isn't configured.
func (h *InboxHandler) unsubscribeURL(userID *string) string {
	if userID == nil || h.frontendURL == "" || h.unsubscribeMAC == nil {
		return ""
	}
	tok := unsubscribe.GenerateToken(*userID, "broadcast", h.unsubscribeMAC)
	return h.frontendURL + "/api/v1/unsubscribe?token=" + tok
}

// specByAddress returns the shared-mailbox spec for an address.
func (h *InboxHandler) specByAddress(address string) (mail.MailboxSpec, bool) {
	for _, s := range h.spec {
		if strings.EqualFold(s.Address, address) && strings.EqualFold(s.Type, "shared") {
			return s, true
		}
	}
	return mail.MailboxSpec{}, false
}

// resolveSendMailboxes finds the JMAP accountId for the shared
// principal (from the principal's own session, which only contains
// its own account) plus the Drafts/Sent folder ids. Stalwart 0.15
// only auto-creates Inbox on principal init, so the first time we
// send from a shared mailbox we create the Drafts/Sent folders
// ourselves via Mailbox/set — idempotent because we enumerate
// first.
func (h *InboxHandler) resolveSendMailboxes(ctx context.Context, jmap *mail.JMAPClient) (accountID, draftsID, sentID string, err error) {
	accounts, err := jmap.SessionAccounts(ctx)
	if err != nil {
		return "", "", "", err
	}
	if len(accounts) == 0 {
		return "", "", "", errInboxNotFound
	}
	accountID = accounts[0]
	mboxes, err := jmap.ListMailboxes(ctx, accountID)
	if err != nil {
		return "", "", "", err
	}
	for _, m := range mboxes {
		switch strings.ToLower(m.Role) {
		case "drafts":
			draftsID = m.ID
		case "sent":
			sentID = m.ID
		}
	}
	if draftsID == "" {
		id, cerr := jmap.CreateMailbox(ctx, accountID, "Drafts", "drafts")
		if cerr != nil {
			return "", "", "", fmt.Errorf("create Drafts: %w", cerr)
		}
		draftsID = id
		h.log.Info().Str("account", accountID).Str("mailbox", id).Msg("created Drafts folder on demand")
	}
	if sentID == "" {
		id, cerr := jmap.CreateMailbox(ctx, accountID, "Sent", "sent")
		if cerr != nil {
			return "", "", "", fmt.Errorf("create Sent: %w", cerr)
		}
		sentID = id
		h.log.Info().Str("account", accountID).Str("mailbox", id).Msg("created Sent folder on demand")
	}
	return accountID, draftsID, sentID, nil
}

// sharedJMAP returns a JMAPClient authenticated as the shared principal
// for the given address, using the service password from the password map.
func (h *InboxHandler) sharedJMAP(address string) (*mail.JMAPClient, error) {
	pw := h.passwords.Get(address)
	if pw == "" {
		return nil, fmt.Errorf("no service password for %s", address)
	}
	return h.jmapFact.AsPrincipal(principalLocalPart(address), pw), nil
}

// resolveSharedAccountID returns the JMAP account ID for a shared principal
// by calling SessionAccounts on the shared principal's own JMAP session.
func (h *InboxHandler) resolveSharedAccountID(ctx context.Context, jmap *mail.JMAPClient, address string) (string, error) {
	accounts, err := jmap.SessionAccounts(ctx)
	if err != nil {
		return "", fmt.Errorf("sharedAccountID %s: %w", address, err)
	}
	if len(accounts) == 0 {
		return "", fmt.Errorf("sharedAccountID %s: no accounts in session", address)
	}
	return accounts[0], nil
}

// HandleBlobDownload proxies a JMAP blob to the browser as a download.
// GET /api/v1/admin/inbox/{address}/blob/{blobId}?name=<filename>
func (h *InboxHandler) HandleBlobDownload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorize(w, r)
	if !ok {
		return
	}

	blobID := chi.URLParam(r, "blobId")
	if blobID == "" {
		Error(w, http.StatusBadRequest, "missing blobId")
		return
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "attachment"
	}

	sharedJMAP, err := h.sharedJMAP(spec.Address)
	if err != nil {
		h.log.Warn().Err(err).Str("address", spec.Address).Msg("sharedJMAP unavailable")
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}

	accountID, err := h.resolveSharedAccountID(ctx, sharedJMAP, spec.Address)
	if err != nil {
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}

	ct, body, err := sharedJMAP.DownloadBlob(ctx, accountID, blobID, name)
	if err != nil {
		h.log.Warn().Err(err).Str("blobId", blobID).Msg("blob download failed")
		Error(w, http.StatusBadGateway, "blob unavailable")
		return
	}
	defer body.Close()

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(name)+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	io.Copy(w, body) //nolint:errcheck // headers are sent; a client disconnect has no recovery
}

func sanitizeFilename(name string) string {
	r := strings.NewReplacer(`"`, "", `\`, "", "\n", "", "\r", "")
	return r.Replace(name)
}

var allowedMIMETypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true,
	"image/webp": true, "image/svg+xml": true,
	"application/pdf":    true,
	"application/msword": true,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": true,
	"application/vnd.ms-excel": true,
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": true,
	"text/plain": true, "text/csv": true,
}

const maxUploadBytes = 10 * 1024 * 1024 // 10 MB

// HandleBlobUpload receives a multipart file upload, validates the MIME type,
// and stores it in the JMAP blob store under the shared principal's account.
// POST /api/v1/admin/inbox/{address}/blob
func (h *InboxHandler) HandleBlobUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	spec, ok := h.authorizeWrite(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+1024)
	if err := r.ParseMultipartForm(4 * 1024 * 1024); err != nil { // #nosec G120 -- body capped by MaxBytesReader above
		Error(w, http.StatusBadRequest, "file too large or bad form")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		Error(w, http.StatusBadRequest, "missing file field")
		return
	}
	defer file.Close()

	if header.Size > maxUploadBytes {
		Error(w, http.StatusRequestEntityTooLarge, "file too large (max 10 MB)")
		return
	}

	// Sniff MIME type from the first 512 bytes.
	buf := make([]byte, 512)
	n, _ := file.Read(buf)
	detectedType := http.DetectContentType(buf[:n])
	// Seek back so we can stream the full file.
	if seeker, ok := file.(io.Seeker); ok {
		seeker.Seek(0, io.SeekStart) //nolint:errcheck // multipart files are in memory or a temp file; rewinding to 0 does not fail
	}

	// Use declared Content-Type as canonical; fall back to detected.
	ct := header.Header.Get("Content-Type")
	if ct == "" {
		ct = detectedType
	}
	// Strip parameters (e.g. charset).
	if idx := strings.Index(ct, ";"); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if !allowedMIMETypes[ct] {
		Error(w, http.StatusUnsupportedMediaType, "file type not allowed")
		return
	}

	sharedJMAP, err := h.sharedJMAP(spec.Address)
	if err != nil {
		h.log.Warn().Err(err).Str("address", spec.Address).Msg("sharedJMAP unavailable for blob upload")
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}
	accountID, err := h.resolveSharedAccountID(ctx, sharedJMAP, spec.Address)
	if err != nil {
		h.log.Warn().Err(err).Str("address", spec.Address).Msg("resolveSharedAccountID failed for blob upload")
		Error(w, http.StatusBadGateway, "mail backend unavailable")
		return
	}

	blobID, err := sharedJMAP.UploadBlob(ctx, accountID, ct, file)
	if err != nil {
		h.log.Warn().Err(err).Msg("blob upload failed")
		Error(w, http.StatusBadGateway, "upload failed")
		return
	}

	JSON(w, http.StatusOK, map[string]any{
		"blobId": blobID,
		"name":   header.Filename,
		"size":   header.Size,
		"type":   ct,
	})
}

// HandleProxyImage proxies remote images through the server with SSRF guards.
// GET /api/v1/admin/inbox/proxy-image?url=<encoded>
func (h *InboxHandler) HandleProxyImage(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	if raw == "" {
		Error(w, http.StatusBadRequest, "missing url")
		return
	}

	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		Error(w, http.StatusBadRequest, "invalid url")
		return
	}

	// Fast, friendly refusal for hosts that plainly resolve inward. The
	// authoritative check is refuseNonPublicDial, because the answer here
	// can differ from the one the dial later gets (DNS rebinding).
	host := parsed.Hostname()
	addrs, err := net.DefaultResolver.LookupHost(r.Context(), host)
	if err != nil || len(addrs) == 0 {
		Error(w, http.StatusBadGateway, "could not resolve host")
		return
	}
	for _, a := range addrs {
		if isPrivateIP(a) {
			Error(w, http.StatusForbidden, "forbidden host")
			return
		}
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, raw, nil) // #nosec G704 -- every dial, redirects included, is vetted by refuseNonPublicDial
	if err != nil {
		Error(w, http.StatusBadRequest, "invalid url")
		return
	}
	req.Header.Set("User-Agent", "Brygge-ImageProxy/1.0")

	resp, err := newImageProxyClient().Do(req) // #nosec G704 -- every dial, redirects included, is vetted by refuseNonPublicDial
	if err != nil {
		Error(w, http.StatusBadGateway, "upstream error")
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "image/") {
		Error(w, http.StatusBadGateway, "not an image")
		return
	}

	w.Header().Set("Content-Type", ct)
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "max-age=3600")
	w.WriteHeader(http.StatusOK)
	io.Copy(w, io.LimitReader(resp.Body, 5*1024*1024)) //nolint:errcheck // headers are sent; a client disconnect has no recovery
}

// errForbiddenDial marks a proxy dial refused because the resolved address
// is not publicly routable.
var errForbiddenDial = errors.New("forbidden: non-public address")

// newImageProxyClient builds the client that fetches user-supplied image
// URLs. The address check lives in Dialer.Control because that hook sees
// the resolved ip:port of every connection attempt — the first request,
// the redirect, and each Happy-Eyeballs fallback — whereas DialContext
// only sees the hostname the URL carried.
func newImageProxyClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: refuseNonPublicDial,
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		// Proxy is deliberately unset: through an environment proxy the
		// dialled address would be the proxy's, so Control would vet the
		// proxy rather than the image host.
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
		},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 1 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// refuseNonPublicDial is a net.Dialer Control hook; address is the
// already-resolved ip:port about to be connected.
func refuseNonPublicDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q", errForbiddenDial, address)
	}
	if isPrivateIP(host) {
		return fmt.Errorf("%w: %s", errForbiddenDial, host)
	}
	return nil
}

// nonPublicPrefixes are special-purpose ranges that netip's
// IsPrivate/IsLoopback/IsGlobalUnicast do not cover but which must never
// be reached from the proxy.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT, incl. Tailscale
	netip.MustParsePrefix("0.0.0.0/8"),     // "this network"
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved, incl. broadcast
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64, maps onto IPv4 space
}

// isPrivateIP reports whether addr is anything other than a publicly
// routable unicast address. An unparseable addr counts as private so that
// callers fail closed.
func isPrivateIP(addr string) bool {
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return true
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() {
		return true
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(ip.WithZone("")) {
			return true
		}
	}
	return false
}

// authorize resolves :address, verifies the caller has the mapped role.
// chi v5 returns the raw URL segment; the `@` in email addresses is
// percent-encoded by the SPA (kasserar%40…), so we decode before
// comparing against the spec.
func (h *InboxHandler) authorize(w http.ResponseWriter, r *http.Request) (mail.MailboxSpec, bool) {
	raw := chi.URLParam(r, "address")
	address, derr := url.PathUnescape(raw)
	if derr != nil {
		address = raw
	}
	for _, s := range h.spec {
		if !strings.EqualFold(s.Address, address) {
			continue
		}
		if !strings.EqualFold(s.Type, "shared") {
			Error(w, http.StatusNotFound, "mailbox not found")
			return mail.MailboxSpec{}, false
		}
		claims := middleware.GetClaims(r.Context())
		if claims == nil {
			Error(w, http.StatusUnauthorized, "authentication required")
			return mail.MailboxSpec{}, false
		}
		if !hasInboxRole(claims.Roles, s.Role) {
			Error(w, http.StatusForbidden, "role required")
			return mail.MailboxSpec{}, false
		}
		return s, true
	}
	Error(w, http.StatusNotFound, "mailbox not found")
	return mail.MailboxSpec{}, false
}

// authorizeWrite is authorize for the routes that change the mailbox or
// act as it (send, archive, attachment upload). A ReadOnly mailbox
// answers 403 there, so no one sends as dmarc-reports@ (BRY-713).
func (h *InboxHandler) authorizeWrite(w http.ResponseWriter, r *http.Request) (mail.MailboxSpec, bool) {
	spec, ok := h.authorize(w, r)
	if !ok {
		return mail.MailboxSpec{}, false
	}
	if spec.ReadOnly {
		Error(w, http.StatusForbidden, "mailbox is read-only")
		return mail.MailboxSpec{}, false
	}
	return spec, true
}

// userCredentials is the part of mail.UserProvisioner the inbox uses.
type userCredentials interface {
	Credentials(ctx context.Context, userID string) (user, password string, ok bool, err error)
	EnsureUserPrincipalByID(ctx context.Context, userID string) (string, error)
}

// userJMAP builds a JMAPClient authenticated as the calling user. A
// user without a stored credential is provisioned on the spot: only a link
// login provisions otherwise, so a board member who logs in with a passkey,
// or whose credential migration 000146 cleared, would see no inbox. The
// /inbox routes are gated on a board-mailbox role, so no applicant gets a
// principal this way.
func (h *InboxHandler) userJMAP(ctx context.Context, userID string) (*mail.JMAPClient, error) {
	if h.provisioner == nil {
		return nil, errUserNotProvisioned
	}
	user, pass, ok, err := h.provisioner.Credentials(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		if _, err := h.provisioner.EnsureUserPrincipalByID(ctx, userID); err != nil {
			h.log.Warn().Err(err).Str("user_id", userID).Msg("lazy stalwart provisioning failed")
			return nil, errUserNotProvisioned
		}
		// The new principal gets its shared-mailbox grants from the next
		// reconcile pass; run one now instead of waiting for the tick.
		if h.onProvisioned != nil {
			h.onProvisioned(userID)
		}
		user, pass, ok, err = h.provisioner.Credentials(ctx, userID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errUserNotProvisioned
		}
	}
	return h.jmapFact.AsPrincipal(user, pass), nil
}

// SetProvisionedHook sets the function userJMAP calls after it provisions a
// user, so the shared-mailbox grants follow at once.
func (h *InboxHandler) SetProvisionedHook(f func(userID string)) {
	h.onProvisioned = f
}

// sharedAccountID returns the JMAP id of the shared mailbox's owner
// principal. Lazily populated via admin's Principal/get; cached for
// the process lifetime since JMAP ids are stable on Stalwart 0.15.
func (h *InboxHandler) sharedAccountID(ctx context.Context, address string) (string, error) {
	key := strings.ToLower(address)
	h.mu.RLock()
	if id, ok := h.sharedIDs[key]; ok {
		h.mu.RUnlock()
		return id, nil
	}
	h.mu.RUnlock()

	admin := h.jmapFact.AsPrincipal(h.adminUser, h.adminPass)
	accounts, err := admin.SessionAccounts(ctx)
	if err != nil {
		return "", err
	}
	if len(accounts) == 0 {
		return "", errInboxNotFound
	}
	principals, err := admin.ListPrincipals(ctx, accounts[0])
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range principals {
		if p.Email != "" {
			h.sharedIDs[strings.ToLower(p.Email)] = p.ID
		}
	}
	if id, ok := h.sharedIDs[key]; ok {
		return id, nil
	}
	return "", errInboxNotFound
}

// resolveFolder finds a folder of a shared mailbox by selector, scoped
// by the user's JMAP session. Stalwart honors shareWith on cross-account
// Mailbox/get calls — the user can enumerate the shared owner's folders
// even though the owner is a different principal.
//
// An empty or "inbox" selector resolves the Inbox, creating it on demand
// (Stalwart only auto-creates Inbox on first login, so a never-visited
// principal may still be missing it). Any other selector matches a
// folder by role first, then case-insensitively by name; an unmatched
// selector falls back to the Inbox so a stale ?folder= URL never 404s.
func (h *InboxHandler) resolveFolder(ctx context.Context, userJMAP *mail.JMAPClient, address, folder string) (accountID, mailboxID string, err error) {
	accountID, err = h.sharedAccountID(ctx, address)
	if err != nil {
		return "", "", err
	}
	mboxes, err := userJMAP.ListMailboxes(ctx, accountID)
	if err != nil {
		return "", "", err
	}
	if m, ok := pickFolder(mboxes, folder); ok {
		return accountID, m.ID, nil
	}
	id, cerr := userJMAP.CreateMailbox(ctx, accountID, "Inbox", "inbox")
	if cerr != nil {
		return "", "", fmt.Errorf("create Inbox for %s: %w", address, cerr)
	}
	h.log.Info().Str("address", address).Str("mailbox", id).Msg("created Inbox folder on demand")
	return accountID, id, nil
}

// pickFolder resolves a folder selector against a mailbox's folders.
// A non-empty, non-"inbox" selector matches by role first, then
// case-insensitively by name. An empty/"inbox"/unmatched selector falls
// back to the Inbox so a stale ?folder= URL never errors. ok is false
// only when no Inbox folder exists (caller creates it on demand).
func pickFolder(mboxes []mail.Mailbox, selector string) (mail.Mailbox, bool) {
	if sel := strings.TrimSpace(selector); sel != "" && !strings.EqualFold(sel, "inbox") {
		for _, m := range mboxes {
			if strings.EqualFold(m.Role, sel) || strings.EqualFold(m.Name, sel) {
				return m, true
			}
		}
		// Unknown selector — fall through to the Inbox.
	}
	for _, m := range mboxes {
		if strings.EqualFold(m.Role, "inbox") {
			return m, true
		}
	}
	return mail.Mailbox{}, false
}

// resolveArchive finds the Archive folder of a shared mailbox, creating
// it on demand. Stalwart only auto-creates Inbox on principal init, so
// the first archive from a mailbox has to create Archive itself — the
// same on-demand pattern the send path uses for Drafts/Sent.
func (h *InboxHandler) resolveArchive(ctx context.Context, userJMAP *mail.JMAPClient, address string) (accountID, mailboxID string, err error) {
	accountID, err = h.sharedAccountID(ctx, address)
	if err != nil {
		return "", "", err
	}
	mboxes, err := userJMAP.ListMailboxes(ctx, accountID)
	if err != nil {
		return "", "", err
	}
	for _, m := range mboxes {
		if strings.EqualFold(m.Role, "archive") {
			return accountID, m.ID, nil
		}
	}
	id, cerr := userJMAP.CreateMailbox(ctx, accountID, "Archive", "archive")
	if cerr != nil {
		return "", "", fmt.Errorf("create Archive for %s: %w", address, cerr)
	}
	h.log.Info().Str("address", address).Str("mailbox", id).Msg("created Archive folder on demand")
	return accountID, id, nil
}

// mailboxCounts returns (totalThreads, unreadThreads) for the inbox
// folder of an address. Failures here are non-fatal — they degrade
// the sidebar badge but don't fail the page load.
func (h *InboxHandler) mailboxCounts(ctx context.Context, userJMAP *mail.JMAPClient, address string) (int, int, error) {
	accountID, err := h.sharedAccountID(ctx, address)
	if err != nil {
		return 0, 0, err
	}
	mboxes, err := userJMAP.ListMailboxes(ctx, accountID)
	if err != nil {
		return 0, 0, err
	}
	for _, m := range mboxes {
		if strings.EqualFold(m.Role, "inbox") {
			return m.TotalThreads, m.UnreadThreads, nil
		}
	}
	return 0, 0, nil
}

func (h *InboxHandler) auditMailboxAction(ctx context.Context, action, address, threadID string) {
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		return
	}
	h.audit.LogAction(ctx, claims.ClubID, claims.UserID, "", action, "mailbox_thread", address+"/"+threadID, nil)
}

func hasInboxRole(roles []string, want string) bool {
	// Empty role means the mailbox is accessible to any board or admin user.
	if want == "" {
		for _, r := range roles {
			if strings.EqualFold(r, "admin") || strings.EqualFold(r, "board") {
				return true
			}
		}
		return false
	}
	for _, r := range roles {
		if strings.EqualFold(r, want) {
			return true
		}
	}
	return false
}

var (
	errInboxNotFound      = inboxFolderErr("inbox folder not found on shared mailbox")
	errUserNotProvisioned = inboxFolderErr("user has no JMAP credentials provisioned")
)

type inboxFolderErr string

func (e inboxFolderErr) Error() string { return string(e) }
