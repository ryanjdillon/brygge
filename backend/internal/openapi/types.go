package openapi

import "time"

// Shared pagination parameters for list endpoints.
type PaginationParams struct {
	Limit  int `query:"limit" minimum:"1" maximum:"100" default:"20" doc:"Items per page"`
	Offset int `query:"offset" minimum:"0" default:"0" doc:"Number of items to skip"`
}

// PaginatedResponse is the standard envelope for paginated list endpoints.
type PaginatedResponse[T any] struct {
	Items   []T  `json:"items" doc:"List of items"`
	Limit   int  `json:"limit" doc:"Applied limit"`
	Offset  int  `json:"offset" doc:"Applied offset"`
	HasMore bool `json:"has_more" doc:"Whether more items exist beyond this page"`
}

// Wrapper response types matching handler map[string]any envelopes.

type AvailabilityResponse struct {
	Dates []DayAvailability `json:"dates" doc:"Availability per date"`
}

type PricingResponse struct {
	Items []PriceItem `json:"items" doc:"Pricing items"`
}

type ProductsResponse struct {
	Products []Product `json:"products" doc:"Product list"`
}

type DocumentsResponse struct {
	Documents []Document `json:"documents" doc:"Document list"`
}

type ConsentsResponse struct {
	Consents []Consent `json:"consents" doc:"User consents"`
}

type DeletionRequestsResponse struct {
	Requests []DeletionRequest `json:"requests" doc:"Deletion requests"`
}

type LegalDocumentsResponse struct {
	Documents []LegalDocument `json:"documents" doc:"Legal documents"`
}

type NotificationPreferencesResponse struct {
	Categories []NotificationPreference `json:"categories" doc:"Notification preference categories"`
}

type NotificationConfigResponse struct {
	Categories []NotificationConfig `json:"categories" doc:"Notification config categories"`
}

// TestPushResult mirrors handlers.testPushResult.
type TestPushResult struct {
	Sent    int `json:"sent" doc:"Subscriptions the push service accepted the test for"`
	Removed int `json:"removed" doc:"Expired subscriptions (404/410) that were deleted"`
	Failed  int `json:"failed" doc:"Subscriptions the push could not be delivered to"`
	Total   int `json:"total" doc:"The caller's subscriptions tried"`
}

// --- Health ---

type HealthServiceStatus struct {
	Database string `json:"database" example:"ok" doc:"Database connectivity status"`
	Redis    string `json:"redis" example:"ok" doc:"Redis connectivity status"`
}

type HealthPoolStats struct {
	TotalConns    int32 `json:"total_conns" doc:"Total connections in pool"`
	IdleConns     int32 `json:"idle_conns" doc:"Idle connections in pool"`
	AcquiredConns int32 `json:"acquired_conns" doc:"Currently acquired connections"`
	MaxConns      int32 `json:"max_conns" doc:"Maximum configured connections"`
}

type HealthResponse struct {
	Status   string              `json:"status" example:"ok" enum:"ok,degraded" doc:"Overall health status"`
	Services HealthServiceStatus `json:"services" doc:"Per-service status"`
	Pool     *HealthPoolStats    `json:"pool,omitempty" doc:"Database connection pool statistics"`
}

// --- Features ---

type FeaturesResponse struct {
	Bookings bool `json:"bookings" doc:"Bookings module enabled"`
	Projects bool `json:"projects" doc:"Projects module enabled"`
	Calendar bool `json:"calendar" doc:"Calendar module enabled"`
	Commerce bool `json:"commerce" doc:"Commerce module enabled"`
}

// --- Weather ---

type WeatherResponse struct {
	Temperature   *float64 `json:"temperature" doc:"Air temperature in °C"`
	WindSpeed     *float64 `json:"wind_speed" doc:"Wind speed in m/s"`
	WindDirection *float64 `json:"wind_direction" doc:"Wind direction in degrees"`
	Humidity      *float64 `json:"humidity" doc:"Relative humidity percentage"`
	SymbolCode    string   `json:"symbol_code" example:"cloudy" doc:"Yr.no weather symbol code"`
}

// --- Map ---

type ClubCoordinatesResponse struct {
	Name      string   `json:"name" example:"Bestum Seilforening" doc:"Club name"`
	Latitude  *float64 `json:"latitude" example:"59.9139" doc:"Club latitude"`
	Longitude *float64 `json:"longitude" example:"10.7522" doc:"Club longitude"`
}

type MapMarker struct {
	ID         string    `json:"id" doc:"Marker UUID"`
	ClubID     string    `json:"club_id" doc:"Club UUID"`
	MarkerType string    `json:"marker_type" example:"waypoint" doc:"Marker type"`
	Label      string    `json:"label" example:"Guest dock" doc:"Display label"`
	Lat        float64   `json:"lat" example:"59.9139" doc:"Latitude"`
	Lng        float64   `json:"lng" example:"10.7522" doc:"Longitude"`
	SortOrder  int       `json:"sort_order" doc:"Display order"`
	CreatedAt  time.Time `json:"created_at" doc:"Creation timestamp"`
}

// --- Contact ---

type ContactRequest struct {
	Name    string `json:"name" minLength:"1" maxLength:"100" doc:"Sender name"`
	Email   string `json:"email" format:"email" maxLength:"254" doc:"Sender email; used as Reply-To on the mail to the club"`
	Subject string `json:"subject" minLength:"1" maxLength:"200" doc:"Subject line"`
	Message string `json:"message" minLength:"10" maxLength:"5000" doc:"Message body"`
	Website string `json:"website,omitempty" doc:"Honeypot; leave empty. A non-empty value is acknowledged but not delivered"`
}

type StatusResponse struct {
	Status string `json:"status" example:"received" doc:"Operation status"`
}

// --- Membership join (BRY-629) ---

type JoinPrice struct {
	Amount      float64 `json:"amount" doc:"Price of joining, in currency units"`
	Currency    string  `json:"currency" example:"NOK"`
	Name        string  `json:"name" doc:"The join price item's name"`
	Description string  `json:"description" doc:"The price item's description, else its name"`
}

type JoinStatusResponse struct {
	Open    bool       `json:"open" doc:"Whether the join form may be used"`
	Price   *JoinPrice `json:"price" doc:"The price of joining; null unless open"`
	Missing []string   `json:"missing" doc:"What keeps joining closed: club, price_item_unset, price_item_inactive, price_item_not_flat, price_item_other_club, or a legal document type not yet published (privacy, statutes, harbour_rules, terms_of_sale). Empty when open"`
	Year    int        `json:"year" doc:"The server's current year, for labelling the dues"`
}

type JoinRequest struct {
	FirstName   string `json:"first_name" minLength:"1" maxLength:"100"`
	LastName    string `json:"last_name" minLength:"1" maxLength:"100"`
	Email       string `json:"email" format:"email" maxLength:"254"`
	Phone       string `json:"phone" minLength:"1" maxLength:"40" doc:"Stored as E.164: eight Norwegian digits get +47; another country needs its + code"`
	AddressLine string `json:"address_line" minLength:"1" maxLength:"200" doc:"The home address"`
	PostalCode  string `json:"postal_code" minLength:"1" maxLength:"20"`
	City        string `json:"city" minLength:"1" maxLength:"100"`
	AddressID   string `json:"address_id,omitempty" maxLength:"64" doc:"The id of the address picked from GET /join/address-search. The server looks it up again, stores the register's street, postal code and city, and derives residency from its municipality. Without it, or when the register cannot confirm it, the typed address is saved unverified with residency unknown"`
	Newsletter  bool   `json:"newsletter" doc:"Optional newsletter opt-in"`
	AcceptTerms bool   `json:"accept_terms" doc:"Consent to the privacy policy, statutes, harbour rules and terms of sale; must be true"`
	// ConsentVersions is what the page showed; optional.
	ConsentVersions map[string]string `json:"consent_versions,omitempty" doc:"The version of each required document (privacy, statutes, harbour_rules, terms_of_sale) the page showed. When sent, every one must be the club's current version, else 409 legal_document_stale"`
	Website         string            `json:"website,omitempty" doc:"Honeypot; leave empty. A non-empty value gets the answer a real submission would and is then dropped"`
}

type JoinAddress struct {
	ID            string `json:"id" doc:"The register's id for the address; send it as address_id"`
	Label         string `json:"label" doc:"Street, postal code and city on one line"`
	Street        string `json:"street" doc:"Street and number"`
	PostalCode    string `json:"postal_code" doc:"Postal code"`
	City          string `json:"city" doc:"Postal town"`
	Kommunenummer string `json:"kommunenummer" doc:"The municipality number"`
}

type JoinAddressSearchResponse struct {
	Addresses []JoinAddress `json:"addresses" doc:"At most 8 matches"`
	Fallback  bool          `json:"fallback" doc:"The register could not be searched (error or timeout); the form switches to manual entry"`
}

type JoinConfirmStatusResponse struct {
	Valid     bool   `json:"valid" doc:"Whether the link can still be confirmed"`
	FirstName string `json:"first_name" doc:"The applicant's first name, when valid"`
	Email     string `json:"email" doc:"The address the application was made with, when valid; empty otherwise"`
	Code      string `json:"code,omitempty" enum:"join_token_invalid,join_token_used,join_token_expired" doc:"Why the link cannot be confirmed"`
}

type JoinConfirmRequest struct {
	Token string `json:"token" minLength:"1" doc:"The token from the confirmation link"`
}

type JoinConfirmResponse struct {
	CheckoutURL string `json:"checkout_url" doc:"The pay page of the pending join order"`
	OrderToken  string `json:"order_token" doc:"The order's checkout token, as in /betal/{token}"`
}

type MagicLinkVerifyRequest struct {
	Token string `json:"token" minLength:"1" doc:"The token from the login link"`
}

type MagicLinkVerifyResponse struct {
	Status string `json:"status" enum:"logged_in" doc:"Always logged_in; the session cookie is set"`
}

type MagicLinkPeekResponse struct {
	Account string `json:"account" doc:"The full address the login link was mailed to: the account it logs in as"`
}

type JoinBankInvoiceResponse struct {
	InvoiceID     string  `json:"invoice_id" doc:"The join faktura's UUID"`
	InvoiceNumber int     `json:"invoice_number" doc:"The faktura number"`
	KID           string  `json:"kid_number" doc:"The KID to pay it with"`
	AccountNumber string  `json:"account_number" doc:"The club's account for faktura payments; empty when none is set"`
	Amount        float64 `json:"amount" doc:"The amount owed"`
	Currency      string  `json:"currency" doc:"Always NOK"`
	DueDate       string  `json:"due_date" format:"date" doc:"The due date (YYYY-MM-DD)"`
	Emailed       bool    `json:"emailed" doc:"Whether this call emailed the faktura; a repeat call never does"`
}

type JoinMeResponse struct {
	State       string                   `json:"state" enum:"awaiting_payment,bank_invoice,member,none" doc:"Where the signed-in user's join stands"`
	CheckoutURL string                   `json:"checkout_url,omitempty" doc:"The pay page of what is left to pay (awaiting_payment, bank_invoice)"`
	BankInvoice *JoinBankInvoiceResponse `json:"bank_invoice,omitempty" doc:"The owed join faktura (bank_invoice); emailed is always false"`
}

// --- Auth ---

type UserProfile struct {
	ID    string   `json:"id" doc:"User UUID"`
	Email string   `json:"email" doc:"Email address"`
	Name  string   `json:"name" doc:"Full name"`
	Phone string   `json:"phone" doc:"Phone number"`
	Roles []string `json:"roles" doc:"Assigned roles"`
}

// --- Bookings ---

type BookingResource struct {
	ID           string    `json:"id" doc:"Resource UUID"`
	ClubID       string    `json:"club_id" doc:"Club UUID"`
	Type         string    `json:"type" doc:"Resource type key"`
	Name         string    `json:"name" doc:"Resource name"`
	Description  string    `json:"description" doc:"Resource description"`
	Capacity     int       `json:"capacity" doc:"Total capacity"`
	PricePerUnit float64   `json:"price_per_unit" doc:"Price per booking unit"`
	Unit         string    `json:"unit" doc:"Booking unit (e.g. night, hour)"`
	CreatedAt    time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt    time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type Booking struct {
	ID             string    `json:"id" doc:"Booking UUID"`
	ResourceID     string    `json:"resource_id" doc:"Resource UUID"`
	ResourceUnitID *string   `json:"resource_unit_id,omitempty" doc:"Resource unit UUID"`
	UserID         *string   `json:"user_id,omitempty" doc:"Booking member UUID"`
	ClubID         string    `json:"club_id" doc:"Club UUID"`
	StartDate      time.Time `json:"start_date" doc:"Start date (ISO 8601)"`
	EndDate        time.Time `json:"end_date" doc:"End date (ISO 8601)"`
	Status         string    `json:"status" enum:"pending,confirmed,cancelled,completed,no_show" doc:"Booking status"`
	GuestName      *string   `json:"guest_name,omitempty" doc:"Guest name"`
	GuestEmail     *string   `json:"guest_email,omitempty" doc:"Guest email"`
	GuestPhone     *string   `json:"guest_phone,omitempty" doc:"Guest phone"`
	PaymentID      *string   `json:"payment_id,omitempty" doc:"Payment UUID"`
	BoatLengthM    *float64  `json:"boat_length_m,omitempty" doc:"Boat length in metres"`
	BoatBeamM      *float64  `json:"boat_beam_m,omitempty" doc:"Boat beam in metres"`
	BoatDraftM     *float64  `json:"boat_draft_m,omitempty" doc:"Boat draft in metres"`
	Notes          string    `json:"notes" doc:"Optional notes"`
	CreatedAt      time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt      time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type BookingAdmin struct {
	Booking
	ResourceName string  `json:"resource_name" doc:"Resource display name"`
	ResourceType string  `json:"resource_type" doc:"Resource type"`
	UserName     *string `json:"user_name,omitempty" doc:"Booking member name"`
	UserEmail    *string `json:"user_email,omitempty" doc:"Booking member email"`
}

type CreateBookingRequest struct {
	ResourceType string   `json:"resource_type" doc:"Resource type to book"`
	StartDate    string   `json:"start_date" doc:"Start date (ISO 8601)"`
	EndDate      string   `json:"end_date" doc:"End date (ISO 8601)"`
	BoatLengthM  *float64 `json:"boat_length_m,omitempty" doc:"Boat length in metres"`
	BoatBeamM    *float64 `json:"boat_beam_m,omitempty" doc:"Boat beam in metres"`
	BoatDraftM   *float64 `json:"boat_draft_m,omitempty" doc:"Boat draft in metres"`
	Season       string   `json:"season,omitempty" doc:"Season identifier"`
	GuestName    string   `json:"guest_name,omitempty" doc:"Guest name"`
	GuestEmail   string   `json:"guest_email,omitempty" doc:"Guest email"`
	GuestPhone   string   `json:"guest_phone,omitempty" doc:"Guest phone"`
	Notes        string   `json:"notes,omitempty" doc:"Optional notes"`
}

type DayAvailability struct {
	Date           string `json:"date" doc:"Date (YYYY-MM-DD)"`
	TotalUnits     int    `json:"total_units" doc:"Total bookable units"`
	AvailableUnits int    `json:"available_units" doc:"Currently available units"`
}

type TodayAvailability struct {
	Available int `json:"available" doc:"Available units today"`
	Total     int `json:"total" doc:"Total units"`
}

type HoistSlot struct {
	Start     string  `json:"start" example:"08:00" doc:"Slot start time"`
	End       string  `json:"end" example:"10:00" doc:"Slot end time"`
	Available bool    `json:"available" doc:"Whether slot is available"`
	BookedBy  *string `json:"booked_by,omitempty" doc:"Name of member who booked"`
}

type HoistSlotsResponse struct {
	Date                string      `json:"date" doc:"Date (YYYY-MM-DD)"`
	SlotDurationMinutes int         `json:"slot_duration_minutes" doc:"Duration per slot"`
	Slots               []HoistSlot `json:"slots" doc:"Available time slots"`
}

// --- Calendar ---

type CalendarEvent struct {
	ID          string    `json:"id" doc:"Event UUID"`
	ClubID      string    `json:"club_id" doc:"Club UUID"`
	Title       string    `json:"title" doc:"Event title"`
	Description string    `json:"description" doc:"Event description"`
	Location    string    `json:"location" doc:"Event location"`
	StartTime   time.Time `json:"start_time" doc:"Start date/time (ISO 8601)"`
	EndTime     time.Time `json:"end_time" doc:"End date/time (ISO 8601)"`
	Tag         string    `json:"tag" doc:"Event tag/category"`
	IsPublic    bool      `json:"is_public" doc:"Whether event is publicly visible"`
	CreatedBy   string    `json:"created_by" doc:"Creator user UUID"`
	CreatedAt   time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt   time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type CreateEventRequest struct {
	Title       string `json:"title" minLength:"1" doc:"Event title"`
	Description string `json:"description,omitempty" doc:"Event description"`
	Location    string `json:"location,omitempty" doc:"Event location"`
	StartTime   string `json:"start_time" doc:"Start date/time (ISO 8601)"`
	EndTime     string `json:"end_time" doc:"End date/time (ISO 8601)"`
	Tag         string `json:"tag,omitempty" doc:"Event tag/category"`
	IsPublic    bool   `json:"is_public" doc:"Whether event is publicly visible"`
}

// --- Members ---

type DirectoryMember struct {
	FullName string  `json:"full_name" doc:"Member's full name"`
	Phone    *string `json:"phone,omitempty" doc:"Phone number"`
	Email    *string `json:"email,omitempty" doc:"Email address"`
}

// MyMembership is the caller's membership state and what cancelling it
// affects (BRY-633).
type MyMembership struct {
	MemberSince      *string    `json:"member_since" format:"date" doc:"Date membership was granted; null when unknown"`
	CancelledAt      *time.Time `json:"cancelled_at" doc:"When the member cancelled; null when not cancelled"`
	EndsOn           *string    `json:"ends_on" format:"date" doc:"Last day of membership after a cancellation (31 December of the year cancelled); null when not cancelled"`
	CancelEndsOn     string     `json:"cancel_ends_on" format:"date" doc:"The ends_on a cancellation made now would set"`
	CanUndo          bool       `json:"can_undo" doc:"The cancellation can still be undone: cancelled and the member still active"`
	OpenInvoices     int        `json:"open_invoices" doc:"Fakturas the member still owes"`
	HoldsSlip        bool       `json:"holds_slip" doc:"Holds an active permanent slip assignment"`
	HarborShareOwner bool       `json:"harbor_share_owner" doc:"Owns a harbor share (moloandel)"`
	OnWaitingList    bool       `json:"on_waiting_list" doc:"Has an active or offered waiting-list entry"`
	BoardRoles       []string   `json:"board_roles" doc:"Board roles the member holds, which end with the membership"`
}

type MemberProfile struct {
	ID              string    `json:"id" doc:"Member UUID"`
	ClubID          string    `json:"club_id" doc:"Club UUID"`
	Email           string    `json:"email" doc:"Email address"`
	FullName        string    `json:"full_name" doc:"Full name"`
	Phone           string    `json:"phone" doc:"Phone number"`
	AddressLine     string    `json:"address_line" doc:"Street address"`
	PostalCode      string    `json:"postal_code" doc:"Postal code"`
	City            string    `json:"city" doc:"City"`
	IsLocal         bool      `json:"is_local" doc:"Whether member is a local resident"`
	HideInDirectory bool      `json:"hide_in_directory" doc:"Hide me from the member directory and harbor map. A member who holds a board role is still listed in the directory with name and email; only the phone follows this setting."`
	CreatedAt       time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt       time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type MemberSlip struct {
	SlipID     string   `json:"slip_id" doc:"Slip UUID"`
	Number     string   `json:"number" doc:"Slip number"`
	Section    string   `json:"section" doc:"Harbor section"`
	LengthM    *float64 `json:"length_m,omitempty" doc:"Length in metres"`
	WidthM     *float64 `json:"width_m,omitempty" doc:"Width in metres"`
	DepthM     *float64 `json:"depth_m,omitempty" doc:"Depth in metres"`
	Status     string   `json:"status" doc:"Slip status"`
	AssignedAt string   `json:"assigned_at" doc:"Assignment date"`
}

type DashboardSlip struct {
	Number   string `json:"number" doc:"Slip number"`
	Location string `json:"location" doc:"Harbor section/location"`
}

type DashboardResponse struct {
	MembershipStatus      string         `json:"membershipStatus" doc:"Current membership status"`
	QueuePosition         *int           `json:"queuePosition" doc:"Position in waiting list"`
	QueueTotal            *int           `json:"queueTotal" doc:"Total entries in waiting list"`
	Slip                  *DashboardSlip `json:"slip,omitempty" doc:"Assigned slip info"`
	UpcomingBookingsCount int            `json:"upcomingBookingsCount" doc:"Number of upcoming bookings"`
}

type MemberInvoice struct {
	ID                string                   `json:"id" doc:"Invoice UUID"`
	InvoiceNumber     int                      `json:"invoice_number" doc:"Sequential invoice number"`
	KID               string                   `json:"kid_number" doc:"KID payment reference"`
	TotalAmount       float64                  `json:"total_amount" doc:"Total amount due"`
	IssueDate         string                   `json:"issue_date" doc:"Issue date (YYYY-MM-DD)"`
	DueDate           string                   `json:"due_date" doc:"Due date (YYYY-MM-DD)"`
	SentAt            *string                  `json:"sent_at,omitempty" doc:"When the invoice was sent"`
	Paid              bool                     `json:"paid" doc:"Whether a payment is linked to the invoice"`
	PaymentReceived   bool                     `json:"payment_received" doc:"An online payment was seen via webhook but settlement is not yet reconciled"`
	CreditNote        bool                     `json:"credit_note" doc:"A credit note (negative total): money the club owes back, never a bill"`
	Credited          bool                     `json:"credited" doc:"Settled by a linked credit note"`
	Owed              bool                     `json:"owed" doc:"Whether the member still owes this faktura; false for paid, credited, credit notes and 0 kr (fully exempted) fakturas"`
	AmountDue         float64                  `json:"amount_due,omitempty" doc:"What is left to pay: the total less credit from credit notes deducted from it"`
	PriceItemName     string                   `json:"price_item_name" doc:"Price item name, if any"`
	Description       string                   `json:"description" doc:"First invoice-line description"`
	HasPDF            bool                     `json:"has_pdf" doc:"Whether a downloadable PDF exists for this invoice"`
	RefundDocument    bool                     `json:"refund_document,omitempty" doc:"A credit note a card refund issued: it repays the card payment and is never credit the club still owes"`
	RefundState       string                   `json:"refund_state,omitempty" enum:"none,partial,full" doc:"How much of this faktura a card refund returned"`
	RefundedAmount    float64                  `json:"refunded_amount,omitempty" doc:"Kr returned to the card"`
	RefundCreditNotes []MemberRefundCreditNote `json:"refund_credit_notes,omitempty" doc:"The credit notes that did it"`
}

type MemberRefundCreditNote struct {
	ID     string  `json:"id" doc:"Credit note UUID"`
	Number int     `json:"number" doc:"Credit note number"`
	Amount float64 `json:"amount" doc:"Kr credited"`
	HasPDF bool    `json:"has_pdf" doc:"Whether a downloadable PDF exists"`
}

// --- Boats ---

type BoatModel struct {
	ID           string    `json:"id" doc:"Model UUID"`
	Manufacturer string    `json:"manufacturer" doc:"Boat manufacturer"`
	Model        string    `json:"model" doc:"Boat model name"`
	YearFrom     *int      `json:"year_from,omitempty" doc:"Production start year"`
	YearTo       *int      `json:"year_to,omitempty" doc:"Production end year"`
	LengthM      *float64  `json:"length_m,omitempty" doc:"Length in metres"`
	BeamM        *float64  `json:"beam_m,omitempty" doc:"Beam in metres"`
	DraftM       *float64  `json:"draft_m,omitempty" doc:"Draft in metres"`
	WeightKg     *float64  `json:"weight_kg,omitempty" doc:"Weight in kilograms"`
	BoatType     string    `json:"boat_type" doc:"Type classification"`
	Source       string    `json:"source" doc:"Data source"`
	CreatedAt    time.Time `json:"created_at" doc:"Creation timestamp"`
}

type Boat struct {
	ID                    string     `json:"id" doc:"Boat UUID"`
	UserID                string     `json:"user_id" doc:"Owner user UUID"`
	ClubID                string     `json:"club_id" doc:"Club UUID"`
	Name                  string     `json:"name" doc:"Boat name"`
	Type                  string     `json:"type" doc:"Boat type"`
	Manufacturer          string     `json:"manufacturer" doc:"Manufacturer"`
	Model                 string     `json:"model" doc:"Model name"`
	LengthM               *float64   `json:"length_m,omitempty" doc:"Length in metres"`
	BeamM                 *float64   `json:"beam_m,omitempty" doc:"Beam in metres"`
	DraftM                *float64   `json:"draft_m,omitempty" doc:"Draft in metres"`
	WeightKg              *float64   `json:"weight_kg,omitempty" doc:"Weight in kilograms"`
	RegistrationNumber    string     `json:"registration_number" doc:"Registration number"`
	MMSI                  string     `json:"mmsi" doc:"MMSI for AIS/DSC"`
	CallSign              string     `json:"call_sign" doc:"Radio call sign"`
	BoatModelID           *string    `json:"boat_model_id,omitempty" doc:"Linked boat model UUID"`
	MeasurementsConfirmed bool       `json:"measurements_confirmed" doc:"Whether measurements are confirmed"`
	ConfirmedBy           *string    `json:"confirmed_by,omitempty" doc:"UUID of confirming user"`
	ConfirmedAt           *time.Time `json:"confirmed_at,omitempty" doc:"Confirmation timestamp"`
	CreatedAt             time.Time  `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt             time.Time  `json:"updated_at" doc:"Last update timestamp"`
}

type UnconfirmedBoat struct {
	ID                 string   `json:"id" doc:"Boat UUID"`
	UserID             string   `json:"user_id" doc:"Owner user UUID"`
	OwnerName          string   `json:"owner_name" doc:"Owner name"`
	Name               string   `json:"name" doc:"Boat name"`
	Type               string   `json:"type" doc:"Boat type"`
	Manufacturer       string   `json:"manufacturer" doc:"Manufacturer"`
	Model              string   `json:"model" doc:"Model name"`
	LengthM            *float64 `json:"length_m,omitempty" doc:"Length in metres"`
	BeamM              *float64 `json:"beam_m,omitempty" doc:"Beam in metres"`
	DraftM             *float64 `json:"draft_m,omitempty" doc:"Draft in metres"`
	WeightKg           *float64 `json:"weight_kg,omitempty" doc:"Weight in kilograms"`
	RegistrationNumber string   `json:"registration_number" doc:"Registration number"`
	BoatModelID        *string  `json:"boat_model_id,omitempty" doc:"Linked boat model UUID"`
	CreatedAt          string   `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt          string   `json:"updated_at" doc:"Last update timestamp"`
}

// --- Slips ---

type Slip struct {
	ID               string   `json:"id" doc:"Slip UUID"`
	Number           string   `json:"number" doc:"Slip number"`
	Section          string   `json:"section" doc:"Harbor section"`
	LengthM          *float64 `json:"length_m,omitempty" doc:"Length in metres"`
	WidthM           *float64 `json:"width_m,omitempty" doc:"Width in metres"`
	DepthM           *float64 `json:"depth_m,omitempty" doc:"Depth in metres"`
	Status           string   `json:"status" enum:"vacant,occupied,reserved,maintenance" doc:"Slip status"`
	Notes            string   `json:"notes" doc:"Free-text admin notes"`
	OccupantName     *string  `json:"occupant_name,omitempty" doc:"Current occupant name"`
	BoatID           *string  `json:"boat_id,omitempty" doc:"Boat linked to the active slip assignment"`
	BoatName         *string  `json:"boat_name,omitempty" doc:"Boat name"`
	BoatManufacturer *string  `json:"boat_manufacturer,omitempty" doc:"Boat manufacturer"`
	BoatModel        *string  `json:"boat_model,omitempty" doc:"Boat model"`
	BoatLengthM      *float64 `json:"boat_length_m,omitempty" doc:"Boat length in metres"`
	BoatBeamM        *float64 `json:"boat_beam_m,omitempty" doc:"Boat beam in metres"`
	BoatWeightKg     *float64 `json:"boat_weight_kg,omitempty" doc:"Boat weight in kg"`
}

// --- Slip Shares ---

type SlipShare struct {
	ID               string    `json:"id" doc:"Share UUID"`
	SlipAssignmentID string    `json:"slip_assignment_id" doc:"Slip assignment UUID"`
	ClubID           string    `json:"club_id" doc:"Club UUID"`
	AvailableFrom    string    `json:"available_from" doc:"Start date"`
	AvailableTo      string    `json:"available_to" doc:"End date"`
	Notes            string    `json:"notes" doc:"Notes"`
	Status           string    `json:"status" doc:"Share status"`
	CreatedAt        time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt        time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type SlipShareAdmin struct {
	SlipShare
	SlipNumber string `json:"slip_number" doc:"Slip number"`
	Section    string `json:"section" doc:"Harbor section"`
	MemberName string `json:"member_name" doc:"Member name"`
}

type SlipShareRebate struct {
	ID           string    `json:"id" doc:"Rebate UUID"`
	SlipShareID  string    `json:"slip_share_id" doc:"Share UUID"`
	BookingID    string    `json:"booking_id" doc:"Booking UUID"`
	NightsRented int       `json:"nights_rented" doc:"Number of nights rented"`
	RebatePct    float64   `json:"rebate_pct" doc:"Rebate percentage"`
	RentalIncome float64   `json:"rental_income" doc:"Total rental income"`
	RebateAmount float64   `json:"rebate_amount" doc:"Calculated rebate amount"`
	Status       string    `json:"status" doc:"Rebate status"`
	CreatedAt    time.Time `json:"created_at" doc:"Creation timestamp"`
}

// --- Waiting List ---

type WaitingListEntry struct {
	ID            string     `json:"id" doc:"Entry UUID"`
	UserID        string     `json:"user_id" doc:"User UUID"`
	ClubID        string     `json:"club_id" doc:"Club UUID"`
	Position      int        `json:"position" doc:"Queue position"`
	IsLocal       bool       `json:"is_local" doc:"Whether member is local resident"`
	Status        string     `json:"status" doc:"Entry status"`
	OfferDeadline *time.Time `json:"offer_deadline,omitempty" doc:"Deadline to accept offer"`
	CreatedAt     time.Time  `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt     time.Time  `json:"updated_at" doc:"Last update timestamp"`
}

type WaitingListEntryAdmin struct {
	WaitingListEntry
	FullName      string   `json:"full_name" doc:"Member full name"`
	Email         string   `json:"email" doc:"Member email"`
	Phone         string   `json:"phone" doc:"Member phone"`
	BoatID        *string  `json:"boat_id,omitempty" doc:"Boat UUID"`
	BoatName      *string  `json:"boat_name,omitempty" doc:"Boat name"`
	BoatBeam      *float64 `json:"boat_beam,omitempty" doc:"Boat beam in metres"`
	BoatConfirmed *bool    `json:"boat_confirmed,omitempty" doc:"Whether boat measurements are confirmed"`
}

type PortalWaitingListEntry struct {
	Position int      `json:"position" doc:"Queue position"`
	IsLocal  bool     `json:"is_local" doc:"Whether member is local resident"`
	IsYou    bool     `json:"is_you" doc:"Whether this is the current user"`
	Name     string   `json:"name" doc:"Member name"`
	Status   string   `json:"status" doc:"Entry status"`
	BoatName *string  `json:"boat_name,omitempty" doc:"Boat name"`
	BoatBeam *float64 `json:"boat_beam,omitempty" doc:"Boat beam in metres"`
}

// --- Notifications ---

type NotificationPreference struct {
	Category string `json:"category" doc:"Notification category"`
	Enabled  bool   `json:"enabled" doc:"Whether enabled"`
	Required bool   `json:"required" doc:"Whether category is required (cannot disable)"`
	Default  bool   `json:"default" doc:"Default enabled state"`
}

type NotificationConfig struct {
	Category string `json:"category" doc:"Notification category"`
	Required bool   `json:"required" doc:"Whether category is required"`
	LeadDays *int   `json:"lead_days,omitempty" doc:"Days before event to notify"`
}

// --- Projects ---

type Project struct {
	ID          string    `json:"id" doc:"Project UUID"`
	ClubID      string    `json:"club_id" doc:"Club UUID"`
	Name        string    `json:"name" doc:"Project name"`
	Description string    `json:"description" doc:"Project description"`
	CreatedBy   string    `json:"created_by" doc:"Creator user UUID"`
	CreatedAt   time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt   time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type ProjectWithCounts struct {
	Project
	TodoCount       int `json:"todo_count" doc:"Number of todo tasks"`
	InProgressCount int `json:"in_progress_count" doc:"Number of in-progress tasks"`
	DoneCount       int `json:"done_count" doc:"Number of completed tasks"`
}

type MaterialItem struct {
	Item     string   `json:"item" doc:"Material name"`
	Quantity *float64 `json:"quantity,omitempty" doc:"Quantity needed"`
	Unit     string   `json:"unit,omitempty" doc:"Unit of measurement"`
	EstCost  *float64 `json:"est_cost,omitempty" doc:"Estimated cost"`
}

type Task struct {
	ID               string         `json:"id" doc:"Task UUID"`
	ProjectID        string         `json:"project_id" doc:"Project UUID"`
	ClubID           string         `json:"club_id" doc:"Club UUID"`
	Title            string         `json:"title" doc:"Task title"`
	Description      string         `json:"description" doc:"Task description"`
	AssigneeID       *string        `json:"assignee_id" doc:"Assignee user UUID"`
	Status           string         `json:"status" doc:"Task status"`
	Priority         string         `json:"priority" doc:"Task priority"`
	DueDate          *string        `json:"due_date,omitempty" doc:"Due date"`
	CreatedBy        string         `json:"created_by" doc:"Creator user UUID"`
	CreatedAt        time.Time      `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt        time.Time      `json:"updated_at" doc:"Last update timestamp"`
	EstimatedHours   *float64       `json:"estimated_hours" doc:"Estimated hours"`
	ActualHours      *float64       `json:"actual_hours" doc:"Actual hours spent"`
	ResponsibleID    *string        `json:"responsible_id" doc:"Responsible person UUID"`
	MaxCollaborators int            `json:"max_collaborators" doc:"Maximum collaborators"`
	Materials        []MaterialItem `json:"materials" doc:"Required materials"`
	ParticipantCount int            `json:"participant_count" doc:"Number of participants"`
}

type GroupedTasks struct {
	Todo       []Task `json:"todo" doc:"Todo tasks"`
	InProgress []Task `json:"in_progress" doc:"In-progress tasks"`
	Done       []Task `json:"done" doc:"Completed tasks"`
}

// --- Products / Commerce ---

type ProductVariant struct {
	ID            string   `json:"id" doc:"Variant UUID"`
	Size          string   `json:"size" doc:"Size"`
	Color         string   `json:"color" doc:"Color"`
	Stock         int      `json:"stock" doc:"Available stock"`
	PriceOverride *float64 `json:"price_override,omitempty" doc:"Price override"`
	ImageURL      string   `json:"image_url" doc:"Variant image URL"`
	SortOrder     int      `json:"sort_order" doc:"Display order"`
}

type Product struct {
	ID          string           `json:"id" doc:"Product UUID"`
	Name        string           `json:"name" doc:"Product name"`
	Description string           `json:"description" doc:"Product description"`
	Price       float64          `json:"price" doc:"Base price"`
	Currency    string           `json:"currency" doc:"Currency code"`
	ImageURL    string           `json:"image_url" doc:"Product image URL"`
	Stock       int              `json:"stock" doc:"Available stock"`
	IsActive    bool             `json:"is_active" doc:"Whether product is active"`
	SortOrder   int              `json:"sort_order" doc:"Display order"`
	Variants    []ProductVariant `json:"variants" doc:"Product variants"`
	CreatedAt   time.Time        `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt   time.Time        `json:"updated_at" doc:"Last update timestamp"`
}

type PriceItem struct {
	ID                  string  `json:"id" doc:"Price item UUID"`
	Category            string  `json:"category" doc:"Price category"`
	Name                string  `json:"name" doc:"Item name"`
	Description         string  `json:"description" doc:"Item description"`
	Amount              float64 `json:"amount" doc:"Price amount"`
	Currency            string  `json:"currency" doc:"Currency code"`
	Unit                string  `json:"unit" doc:"Pricing unit"`
	InstallmentsAllowed bool    `json:"installments_allowed" doc:"Whether installments are allowed"`
	MaxInstallments     int     `json:"max_installments" doc:"Maximum installment count"`
	Metadata            any     `json:"metadata" doc:"Additional metadata"`
	SortOrder           int     `json:"sort_order" doc:"Display order"`
	IsActive            bool    `json:"is_active" doc:"Whether item is active"`
}

// --- Feature Requests ---

type FeatureRequest struct {
	ID          string    `json:"id" doc:"Feature request UUID"`
	ClubID      string    `json:"club_id" doc:"Club UUID"`
	Title       string    `json:"title" doc:"Request title"`
	Description string    `json:"description" doc:"Request description"`
	Status      string    `json:"status" doc:"Request status"`
	SubmittedBy string    `json:"submitted_by" doc:"Submitter user UUID"`
	VoteCount   int       `json:"vote_count" doc:"Total vote count"`
	UserVote    *int      `json:"user_vote" doc:"Current user's vote"`
	CreatedAt   time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt   time.Time `json:"updated_at" doc:"Last update timestamp"`
}

// --- Documents ---

type Document struct {
	ID          string `json:"id" doc:"Document UUID"`
	Title       string `json:"title" doc:"Document title"`
	Filename    string `json:"filename" doc:"Original filename"`
	ContentType string `json:"content_type" doc:"MIME content type"`
	SizeBytes   int64  `json:"size_bytes" doc:"File size in bytes"`
	Visibility  string `json:"visibility" doc:"Visibility level"`
	CreatedAt   string `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt   string `json:"updated_at" doc:"Last update timestamp"`
	UploadedBy  string `json:"uploaded_by" doc:"Uploader user UUID"`
}

// DocumentComment is a single member comment on a document.
type DocumentComment struct {
	ID        string    `json:"id" doc:"Comment UUID"`
	Author    string    `json:"author" doc:"Display name of the comment author"`
	Body      string    `json:"body" doc:"Comment text"`
	CreatedAt time.Time `json:"created_at" doc:"Creation timestamp"`
}

// --- Financials ---

type FinancialSummary struct {
	TotalDuesReceived              float64 `json:"total_dues_received" doc:"Total dues received"`
	TotalOutstanding               float64 `json:"total_outstanding" doc:"Total outstanding amount"`
	TotalOverdue                   float64 `json:"total_overdue" doc:"Total overdue amount"`
	TotalHarborMembershipCollected float64 `json:"total_harbor_membership_collected" doc:"Total harbor membership collected"`
	TotalBookingRevenue            float64 `json:"total_booking_revenue" doc:"Total booking revenue"`
	Year                           *int    `json:"year,omitempty" doc:"Financial year"`
}

type Payment struct {
	ID             string     `json:"id" doc:"Payment UUID"`
	UserID         string     `json:"user_id" doc:"User UUID"`
	UserName       string     `json:"user_name" doc:"User name"`
	UserEmail      string     `json:"user_email" doc:"User email"`
	Type           string     `json:"type" doc:"Payment type"`
	Amount         float64    `json:"amount" doc:"Payment amount"`
	Currency       string     `json:"currency" doc:"Currency code"`
	Status         string     `json:"status" doc:"Payment status"`
	Description    string     `json:"description" doc:"Payment description"`
	DueDate        *time.Time `json:"due_date,omitempty" doc:"Due date"`
	PaidAt         *time.Time `json:"paid_at,omitempty" doc:"Payment date"`
	VippsReference string     `json:"vipps_reference" doc:"Vipps payment reference"`
	CreatedAt      time.Time  `json:"created_at" doc:"Creation timestamp"`
}

type PaymentsListResponse struct {
	Payments []Payment `json:"payments" doc:"List of payments"`
	Total    int       `json:"total" doc:"Total count"`
	Page     int       `json:"page" doc:"Current page"`
	PerPage  int       `json:"per_page" doc:"Items per page"`
}

type OverduePayment struct {
	ID          string  `json:"id" doc:"Payment UUID"`
	UserID      string  `json:"user_id" doc:"User UUID"`
	UserName    string  `json:"user_name" doc:"User name"`
	UserEmail   string  `json:"user_email" doc:"User email"`
	UserPhone   string  `json:"user_phone" doc:"User phone"`
	Type        string  `json:"type" doc:"Payment type"`
	Amount      float64 `json:"amount" doc:"Payment amount"`
	Currency    string  `json:"currency" doc:"Currency code"`
	Description string  `json:"description" doc:"Payment description"`
	DueDate     string  `json:"due_date" doc:"Due date"`
	DaysOverdue int     `json:"days_overdue" doc:"Number of days overdue"`
}

type CreateInvoiceRequest struct {
	UserID         string  `json:"user_id" doc:"User UUID"`
	Type           string  `json:"type" doc:"Invoice type"`
	Amount         float64 `json:"amount" doc:"Invoice amount"`
	Description    string  `json:"description" doc:"Invoice description"`
	DueDate        string  `json:"due_date" doc:"Due date"`
	SkipExemptions bool    `json:"skip_exemptions,omitempty" doc:"Bill the member in full even when one of their board roles is exempt from a line's price item"`
}

// --- Bulk invoicing and role exemptions (BRY-351) ---

type BulkInvoiceRequest struct {
	UserIDs             []string `json:"user_ids" doc:"Members to invoice"`
	FiscalPeriodID      string   `json:"fiscal_period_id" doc:"Fiscal period UUID"`
	PriceItemIDs        []string `json:"price_item_ids,omitempty" doc:"Flat price items to bill"`
	BeamCategories      []string `json:"beam_categories,omitempty" doc:"Tiered categories resolved per boat"`
	DueDate             string   `json:"due_date" doc:"Due date (YYYY-MM-DD)"`
	AllowDuplicateLines bool     `json:"allow_duplicate_lines,omitempty" doc:"Bypass the per-line idempotency check"`
	Preview             bool     `json:"preview,omitempty" doc:"Resolve lines and report exemptions without creating anything"`
	SkipExemptions      []string `json:"skip_exemptions,omitempty" doc:"Exemption keys the operator unticked; those lines are billed in full"`
}

type BulkExemption struct {
	Key         string  `json:"key" doc:"Identifier to pass back in skip_exemptions"`
	UserID      string  `json:"user_id" doc:"Member UUID"`
	PriceItemID string  `json:"price_item_id" doc:"Exempted price item"`
	BoatID      string  `json:"boat_id,omitempty" doc:"Boat the line is for, on boat-bound lines"`
	Description string  `json:"description" doc:"Line description"`
	Amount      float64 `json:"amount" doc:"Amount exempted"`
	Role        string  `json:"role" doc:"Board role granting the exemption"`
}

type BulkInvoiceCreated struct {
	UserID        string   `json:"user_id" doc:"Member UUID"`
	InvoiceID     string   `json:"invoice_id" doc:"Invoice UUID"`
	InvoiceNumber int      `json:"invoice_number" doc:"Invoice number"`
	Amount        float64  `json:"amount" doc:"Invoice total"`
	LineCount     int      `json:"line_count" doc:"Number of lines"`
	DroppedLines  []string `json:"dropped_lines,omitempty" doc:"Lines dropped as already billed"`
}

type BulkInvoiceSkipped struct {
	UserID string `json:"user_id" doc:"Member UUID"`
	Reason string `json:"reason" doc:"Why the member was skipped"`
	Code   string `json:"code,omitempty" enum:"membership_ended" doc:"Machine-readable reason, when the SPA words it itself: membership_ended (the member's cancelled membership ends before the period starts)"`
	EndsOn string `json:"ends_on,omitempty" format:"date" doc:"With code membership_ended: the membership's last day"`
}

type BulkInvoiceResponse struct {
	Created    []BulkInvoiceCreated `json:"created" doc:"Invoices created"`
	Skipped    []BulkInvoiceSkipped `json:"skipped" doc:"Members skipped"`
	Exemptions []BulkExemption      `json:"exemptions" doc:"Role exemptions applied (or, in a preview, that would apply)"`
	Warnings   []string             `json:"warnings,omitempty" doc:"Problems that change the outcome without stopping the run"`
}

type ExemptionRule struct {
	Role        string  `json:"role" doc:"Board role"`
	Category    *string `json:"category,omitempty" doc:"Price category (exactly one of category / price_item_id)"`
	PriceItemID *string `json:"price_item_id,omitempty" doc:"Price item UUID"`
}

type ExemptionSettings struct {
	ExpenseAccount string          `json:"expense_account" doc:"Expense account code exemption lines are booked to"`
	Rules          []ExemptionRule `json:"rules" doc:"Role x price item/category exemptions"`
	BoardRoles     []string        `json:"board_roles" doc:"Roles the rules may use, in display order"`
}

type PutExemptionSettings struct {
	ExpenseAccount string          `json:"expense_account" doc:"Expense account code exemption lines are booked to"`
	Rules          []ExemptionRule `json:"rules" doc:"Role x price item/category exemptions; replaces the current set"`
}

// --- Volunteer ---

type TaskParticipant struct {
	TaskID   string    `json:"task_id" doc:"Task UUID"`
	UserID   string    `json:"user_id" doc:"User UUID"`
	Role     string    `json:"role" doc:"Participant role"`
	Hours    *float64  `json:"hours" doc:"Hours contributed"`
	JoinedAt time.Time `json:"joined_at" doc:"Join timestamp"`
	Name     string    `json:"name" doc:"Participant name. Empty for a member who hides from the directory, unless the caller is board or admin, the participant holds a board role, or it is the caller's own row"`
}

type VolunteerHoursSummary struct {
	UserID         string  `json:"user_id" doc:"User UUID"`
	Name           string  `json:"name" doc:"Member name"`
	SignedUpHours  float64 `json:"signed_up_hours" doc:"Hours signed up for"`
	CompletedHours float64 `json:"completed_hours" doc:"Hours completed"`
	RequiredHours  float64 `json:"required_hours" doc:"Required hours"`
	Remaining      float64 `json:"remaining" doc:"Remaining hours"`
}

// --- GDPR ---

type DeletionRequest struct {
	ID          string     `json:"id" doc:"Request UUID"`
	Status      string     `json:"status" doc:"Request status"`
	RequestedAt time.Time  `json:"requested_at" doc:"Request timestamp"`
	GraceEnd    time.Time  `json:"grace_end" doc:"Grace period end"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty" doc:"Cancellation timestamp"`
	ProcessedAt *time.Time `json:"processed_at,omitempty" doc:"Processing timestamp"`
}

type Consent struct {
	ID          string    `json:"id" doc:"Consent UUID"`
	ConsentType string    `json:"consent_type" doc:"Type of consent"`
	Version     string    `json:"version" doc:"Consent version"`
	GrantedAt   time.Time `json:"granted_at" doc:"Grant timestamp"`
}

type LegalDocument struct {
	ID          string    `json:"id" doc:"Document UUID"`
	DocType     string    `json:"doc_type" doc:"Document type"`
	Version     string    `json:"version" doc:"Document version"`
	Content     string    `json:"content" doc:"Document content"`
	PublishedAt time.Time `json:"published_at" doc:"Publication timestamp"`
}

// --- Admin Users ---

type AdminUser struct {
	ID                 string                `json:"id" doc:"User UUID"`
	FirstName          string                `json:"first_name" doc:"Given name"`
	LastName           string                `json:"last_name" doc:"Family name"`
	FullName           string                `json:"full_name" doc:"Computed: first_name + ' ' + last_name (kept for backwards compat — DIL-230 will drop)"`
	Email              string                `json:"email" doc:"Email address"`
	Phone              string                `json:"phone" doc:"Phone number"`
	AddressLine        string                `json:"address_line" doc:"Street address"`
	PostalCode         string                `json:"postal_code" doc:"Postal code"`
	City               string                `json:"city" doc:"City"`
	IsLocal            bool                  `json:"is_local" doc:"Local-resident rate eligible"`
	AdminNotes         string                `json:"admin_notes" doc:"Free-text admin notes (admin-only)"`
	Slips              []AdminUserSlipDetail `json:"slips" doc:"All active slip assignments for the user"`
	Roles              []string              `json:"roles" doc:"Assigned roles"`
	SlipID             *string               `json:"slip_id,omitempty" doc:"Active slip assignment slip UUID, if any"`
	SlipNumber         string                `json:"slip_number" doc:"Active slip number (empty when unassigned)"`
	SlipSection        string                `json:"slip_section" doc:"Active slip section (empty when unassigned)"`
	SlipAssignmentType string                `json:"slip_assignment_type" doc:"permanent | seasonal | '' when unassigned"`
	CreatedAt          time.Time             `json:"created_at" doc:"Creation timestamp"`
	HarborShareOwner   bool                  `json:"harbor_share_owner" doc:"Owns a paid-up harbor share (moloandel). The only is-owner predicate (BRD-14)."`
	HarborSharePaidOn  *string               `json:"harbor_share_paid_on" format:"date" doc:"Date the harbor share was paid (YYYY-MM-DD); null when not an owner or the date is unknown"`
	RejoinBlocked      bool                  `json:"rejoin_blocked" doc:"The board's 'can't rejoin' mark: the self-service join form points this address to the board instead"`
	MembershipEndsOn   *string               `json:"membership_ends_on" format:"date" doc:"Last day of membership when the member has cancelled (utmeld); null otherwise"`
	MemberSince        *string               `json:"member_since" format:"date" doc:"Date membership was granted; null when unknown"`
	AddressVerified    *bool                 `json:"address_verified,omitempty" doc:"Detail only. true when the address came from Kartverket's address register, false when a joiner typed it by hand (is_local is then unknown), null when it predates the check or the board entered it"`
}

// AdminEmailBounce is a member's last hard delivery outcome to their
// current address.
type AdminEmailBounce struct {
	Status string    `json:"status" enum:"rejected,suppressed,complaint" doc:"rejected: the recipient's server refused it; suppressed: the provider did not send to a listed address; complaint: the member marked club mail as spam"`
	At     time.Time `json:"at" doc:"When the outcome was reported"`
	Detail string    `json:"detail" doc:"The remote server's answer or bounce diagnostic; empty when none was reported"`
}

// AdminEmailBouncesResponse is the response of GET /api/v1/admin/users/email-bounces.
type AdminEmailBouncesResponse struct {
	Bounces map[string]AdminEmailBounce `json:"bounces" doc:"Keyed by user id; members without a bounce are absent"`
}

// AdminUsersListParams are the query parameters of GET /api/v1/admin/users.
// Unknown filter values are ignored and return the unfiltered set.
type AdminUsersListParams struct {
	Limit       int    `query:"limit" minimum:"1" maximum:"500" default:"100" doc:"Items per page"`
	Offset      int    `query:"offset" minimum:"0" default:"0" doc:"Number of items to skip"`
	Sort        string `query:"sort" doc:"Sort key, '-' prefix for descending: first_name, last_name (default), email, phone, created_at, slip, membership, slip_fee, harbor_share, member_since"`
	Spot        string `query:"spot" enum:"permanent,seasonal,none" doc:"Members with an active slip of this type, or with none"`
	Dock        string `query:"dock" doc:"Members with an active slip in this section"`
	Notes       string `query:"notes" enum:"with,without" doc:"Members with or without admin notes"`
	Status      string `query:"status" enum:"deactivated,all,applicant,new_this_year" doc:"Account lifecycle; omitted hides deactivated members. applicant: active people holding the applicant role (a self-service join not yet paid); new_this_year: active members whose member_since falls in the current calendar year"`
	Q           string `query:"q" doc:"Space-separated tokens, each matched against first name, last name and email"`
	HarborShare string `query:"harbor_share" enum:"owner,not_owner" doc:"Harbor share owners or non-owners; combines with spot (owner + none = owners without an active slip)"`
}

// AdminUserSlipDetail is one row of AdminUser.Slips — the read-side
// projection of an active slip assignment, joined to the slip for
// display (section, number) and including the boat that holds it.
type AdminUserSlipDetail struct {
	SlipID         string  `json:"slip_id" doc:"Slip UUID"`
	SlipNumber     string  `json:"slip_number" doc:"Slip number (e.g. 12)"`
	SlipSection    string  `json:"slip_section" doc:"Slip section / dock letter (e.g. A)"`
	AssignmentType string  `json:"assignment_type" doc:"permanent | seasonal"`
	BoatID         *string `json:"boat_id" doc:"Boat UUID holding the slip (null for legacy rows)"`
}

// AdminUserBoatSlipUpdate is the request body for PUT
// /api/v1/admin/users/{userID}/boats/{boatID}/slip — the per-boat write
// path. Pass slip_id=null to release. assignment_type honoured only when
// slip_id is set (defaults to 'permanent').
type AdminUserBoatSlipUpdate struct {
	SlipID         *string `json:"slip_id" doc:"Slip UUID to assign, or null to release"`
	AssignmentType string  `json:"assignment_type,omitempty" doc:"permanent | seasonal (default permanent)"`
}

// AdminUserSlipsAssignment is one row in AdminUserSlipsUpdate.Slips.
type AdminUserSlipsAssignment struct {
	SlipID         string  `json:"slip_id" doc:"Slip UUID"`
	BoatID         *string `json:"boat_id,omitempty" doc:"Owner-boat UUID; required when the user has multiple boats"`
	AssignmentType string  `json:"assignment_type,omitempty" doc:"permanent | seasonal (default permanent)"`
}

// AdminUserSlipsUpdate is the request body for PUT /api/v1/admin/users/{userID}/slips.
// Replaces the user's full set of active slip assignments. Slips not in
// the list are released. New slips must currently be vacant. Type changes
// are applied in place. Pass an empty list to release all.
type AdminUserSlipsUpdate struct {
	Slips []AdminUserSlipsAssignment `json:"slips" doc:"Full desired set of active slip assignments"`
}

// AdminUserUpdate is the request body for PATCH /api/v1/admin/users/{userID}.
// All fields optional — only supplied keys are written. Roles are managed
// via a separate endpoint.
type AdminUserUpdate struct {
	Email             *string `json:"email,omitempty" doc:"Email address (must remain unique per club)"`
	FirstName         *string `json:"first_name,omitempty" doc:"Given name"`
	LastName          *string `json:"last_name,omitempty" doc:"Family name"`
	Phone             *string `json:"phone,omitempty" doc:"Phone number"`
	AddressLine       *string `json:"address_line,omitempty" doc:"Street address"`
	PostalCode        *string `json:"postal_code,omitempty" doc:"Postal code"`
	City              *string `json:"city,omitempty" doc:"City"`
	IsLocal           *bool   `json:"is_local,omitempty" doc:"Local-resident rate eligible"`
	AdminNotes        *string `json:"admin_notes,omitempty" doc:"Free-text admin notes (admin-only, never returned to the member themselves)"`
	HarborShareOwner  *bool   `json:"harbor_share_owner,omitempty" doc:"Harbor share owner; false also clears harbor_share_paid_on"`
	HarborSharePaidOn *string `json:"harbor_share_paid_on,omitempty" doc:"Paid date YYYY-MM-DD, or empty string to clear (date unknown). A date for a non-owner is a 400."`
	RejoinBlocked     *bool   `json:"rejoin_blocked,omitempty" doc:"Set or clear the board's 'can't rejoin' mark (audited as user.rejoin_blocked_set)"`
}

type AdminUsersResponse struct {
	Users      []AdminUser `json:"users" doc:"List of users"`
	TotalCount int         `json:"total_count" doc:"Total user count across the whole club"`
	Limit      int         `json:"limit" doc:"Applied page size"`
	Offset     int         `json:"offset" doc:"Applied row offset"`
}

// AdminUserCreate is the request body for POST /api/v1/admin/users.
// Required fields are email + (first_name OR last_name). full_name is
// accepted as a deprecated fallback for older clients (split on the
// last space) and will be removed alongside DIL-230.
type AdminUserCreate struct {
	Email       string   `json:"email" doc:"Email address (required, unique per club)"`
	FirstName   string   `json:"first_name,omitempty" doc:"Given name (required if last_name and full_name are empty)"`
	LastName    string   `json:"last_name,omitempty" doc:"Family name"`
	FullName    string   `json:"full_name,omitempty" doc:"Deprecated — use first_name and last_name. When supplied alone, the server splits on the last space."`
	Phone       string   `json:"phone,omitempty" doc:"Phone number"`
	AddressLine string   `json:"address_line,omitempty" doc:"Street address"`
	PostalCode  string   `json:"postal_code,omitempty" doc:"Postal code"`
	City        string   `json:"city,omitempty" doc:"City"`
	IsLocal     bool     `json:"is_local,omitempty" doc:"Whether the user qualifies for the local-resident rate"`
	Roles       []string `json:"roles,omitempty" doc:"Initial roles to grant (member, slip_holder, board, harbor_master, treasurer, admin)"`
}

type AdminUserCreateResponse struct {
	ID        string   `json:"id" doc:"New user UUID"`
	Email     string   `json:"email"`
	FirstName string   `json:"first_name"`
	LastName  string   `json:"last_name"`
	FullName  string   `json:"full_name" doc:"Computed convenience field"`
	Roles     []string `json:"roles"`
}

// ImportUsersResultRow records the per-row outcome of a CSV import.
type ImportUsersResultRow struct {
	Row    int    `json:"row" doc:"1-based row number in the CSV (header is row 1)"`
	Email  string `json:"email,omitempty"`
	Status string `json:"status" doc:"created | skipped | error"`
	Error  string `json:"error,omitempty" doc:"Reason when status is skipped or error"`
	UserID string `json:"user_id,omitempty" doc:"New user UUID when status is created"`
}

type ImportUsersResult struct {
	Created int                    `json:"created" doc:"Number of rows successfully created"`
	Total   int                    `json:"total" doc:"Total rows processed"`
	Rows    []ImportUsersResultRow `json:"rows" doc:"Per-row outcome"`
}

// HarborShareState is a member's harbor share fields, as stored or as an
// import row would leave them.
type HarborShareState struct {
	Owner  bool    `json:"owner"`
	PaidOn *string `json:"paid_on" format:"date" doc:"YYYY-MM-DD, or null when unknown"`
}

// HarborShareCandidate is one member an ambiguous name could mean.
type HarborShareCandidate struct {
	UserID      string   `json:"user_id"`
	Name        string   `json:"name"`
	Slips       []string `json:"slips" doc:"Active slips (section + number), to tell same-named members apart"`
	Deactivated bool     `json:"deactivated"`
}

// HarborShareImportRow is the outcome of one CSV row. email and name echo the
// uploaded file only.
type HarborShareImportRow struct {
	Row               int                    `json:"row" doc:"1-based row number in the CSV (header is row 1)"`
	Email             string                 `json:"email,omitempty" doc:"Email as uploaded"`
	Name              string                 `json:"name,omitempty" doc:"Name as uploaded"`
	UserID            string                 `json:"user_id,omitempty" doc:"Matched member"`
	Outcome           string                 `json:"outcome" enum:"set,date_added,unchanged,conflict,not_owner_but_set,duplicate,skipped,unmatched,ambiguous,error"`
	Deactivated       bool                   `json:"deactivated" doc:"The matched member is deactivated (still set: they own the share)"`
	Resolved          bool                   `json:"resolved" doc:"Matched through a resolution the operator picked"`
	ResolutionDropped bool                   `json:"resolution_dropped" doc:"Dry run only: the row now matches a member by itself, so its resolution was ignored; drop it before applying, as the apply refuses it"`
	Current           *HarborShareState      `json:"current,omitempty" doc:"The member's stored state, when matched"`
	Proposed          *HarborShareState      `json:"proposed,omitempty" doc:"The state a set or date_added row writes"`
	Candidates        []HarborShareCandidate `json:"candidates,omitempty" doc:"Members an ambiguous name could mean"`
	Message           string                 `json:"message,omitempty" doc:"Reason for error and duplicate rows, or a dropped resolution"`
}

// HarborShareImportCounts counts rows per outcome.
type HarborShareImportCounts struct {
	Set            int `json:"set"`
	DateAdded      int `json:"date_added"`
	Unchanged      int `json:"unchanged"`
	Conflict       int `json:"conflict"`
	NotOwnerButSet int `json:"not_owner_but_set"`
	Duplicate      int `json:"duplicate"`
	Skipped        int `json:"skipped"`
	Unmatched      int `json:"unmatched"`
	Ambiguous      int `json:"ambiguous"`
	Error          int `json:"error"`
}

// HarborShareImportResult is the dry run or applied result of a harbor share
// import.
type HarborShareImportResult struct {
	DryRun    bool                    `json:"dry_run"`
	Counts    HarborShareImportCounts `json:"counts"`
	Rows      []HarborShareImportRow  `json:"rows"`
	PlanToken string                  `json:"plan_token" doc:"Identifies this plan; send it back with dry_run=false to apply exactly what was previewed"`
}

// --- Broadcasts ---

type Broadcast struct {
	ID         string    `json:"id" doc:"Broadcast UUID"`
	Subject    string    `json:"subject" doc:"Email subject"`
	Body       string    `json:"body" doc:"Email body"`
	Recipients string    `json:"recipients" doc:"Recipient group (all, members, board, slip_holders)"`
	SentBy     string    `json:"sent_by" doc:"Sender user UUID"`
	SentAt     time.Time `json:"sent_at" doc:"Send timestamp"`
	CreatedAt  time.Time `json:"created_at" doc:"Creation timestamp"`
}

// FAQ — per-club public FAQ content (BRY-241). Text is free-form in the
// club's own language; group_key is a fixed set the public page orders and
// labels via i18n chrome.
type FaqItem struct {
	ID        string    `json:"id" doc:"FAQ item UUID"`
	GroupKey  string    `json:"group_key" enum:"newcomers,members,deposit,general" doc:"Section key"`
	Position  int       `json:"position" doc:"Order within the group"`
	Question  string    `json:"question" doc:"Question text"`
	Answer    string    `json:"answer" doc:"Answer text"`
	LinkURL   *string   `json:"link_url,omitempty" doc:"Optional link URL (internal path or external URL)"`
	LinkLabel *string   `json:"link_label,omitempty" doc:"Optional link label"`
	Published bool      `json:"published" doc:"Whether the item is publicly visible"`
	CreatedAt time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt time.Time `json:"updated_at" doc:"Update timestamp"`
}

type FaqListResponse struct {
	Items []FaqItem `json:"items" doc:"FAQ items"`
}

// --- Passkeys (WebAuthn) ---

type PasskeyInfo struct {
	ID             string     `json:"id" doc:"Credential UUID"`
	Name           string     `json:"name" doc:"User-facing label"`
	Transports     []string   `json:"transports" doc:"Authenticator transports (usb, nfc, ble, internal, hybrid)"`
	BackupEligible bool       `json:"backup_eligible" doc:"Whether the credential can be backed up / synced across devices"`
	BackupState    bool       `json:"backup_state" doc:"Whether the credential has been backed up / synced"`
	CreatedAt      time.Time  `json:"created_at" doc:"When the passkey was registered"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty" doc:"When the passkey was last used"`
}

type PasskeyListResponse struct {
	Passkeys []PasskeyInfo `json:"passkeys" doc:"The member's registered passkeys"`
}

type PasskeyRenameRequest struct {
	Name string `json:"name" doc:"New label for the passkey"`
}

type PasskeyAdminResetResponse struct {
	Message string `json:"message"`
	Removed int    `json:"removed" doc:"Number of passkeys removed"`
}

// PasskeyCeremony is the opaque WebAuthn JSON exchanged during begin/finish —
// creation/assertion options or the authenticator's response. The browser
// handles it via @simplewebauthn/browser; documented here as a free-form object.
type PasskeyCeremony map[string]any

type PasskeyLoginBeginResponse struct {
	Options     PasskeyCeremony `json:"options" doc:"WebAuthn assertion options for startAuthentication"`
	ChallengeID string          `json:"challenge_id" doc:"Opaque id echoed back on login finish"`
}

type FaqWriteRequest struct {
	GroupKey  string  `json:"group_key" enum:"newcomers,members,deposit,general" doc:"Section key"`
	Question  string  `json:"question" doc:"Question text"`
	Answer    string  `json:"answer" doc:"Answer text"`
	LinkURL   *string `json:"link_url,omitempty" doc:"Optional link URL"`
	LinkLabel *string `json:"link_label,omitempty" doc:"Optional link label"`
	Published bool    `json:"published" doc:"Whether the item is publicly visible"`
}

type FaqReorderRequest struct {
	GroupKey string   `json:"group_key" enum:"newcomers,members,deposit,general" doc:"Section key"`
	IDs      []string `json:"ids" doc:"Item IDs in the desired order"`
}

type FaqIDResponse struct {
	ID string `json:"id" doc:"Created FAQ item UUID"`
}
