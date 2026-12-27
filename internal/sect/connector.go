package sect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultConnectorTimeout = 10 * time.Second
	maxConnectorBodyBytes   = 2 << 20 // 2 MiB
)

var (
	ErrNotAuthorized    = errors.New("sect: connector fetch requires explicit user authorization")
	ErrMissingSourceURL = errors.New("sect: connector source URL is required")
	ErrInvalidSourceURL = errors.New("sect: connector source URL is invalid")
	ErrInsecureEndpoint = errors.New("sect: non-loopback endpoint must use HTTPS")
	ErrConnectorAuth    = errors.New("sect: connector endpoint rejected credentials")
	ErrUpstreamStatus   = errors.New("sect: connector endpoint returned unexpected status")
	ErrMalformedPayload = errors.New("sect: connector payload is malformed")
)

// ConnectorAuth provides explicit authorization and transport details for a read-only fetch.
// Credential fields are excluded from JSON serialization to prevent accidental logging.
type ConnectorAuth struct {
	ExplicitlyAuthorized bool              `json:"explicitly_authorized"`
	SourceURL            string            `json:"source_url"`
	SourceName           string            `json:"source_name,omitempty"`
	BearerToken          string            `json:"-"`
	Headers              map[string]string `json:"-"`
}

// ConnectorResult wraps entitlements returned by a read-only official connector
// together with provenance metadata.
type ConnectorResult struct {
	Source       string            `json:"source"`
	FetchedAt    time.Time         `json:"fetched_at"`
	EffectiveAt  time.Time         `json:"effective_at"`
	RawSHA256    string            `json:"raw_sha256"`
	HTTPStatus   int               `json:"http_status"`
	Entitlements []Entitlement     `json:"entitlements"`
	EvidenceMeta map[string]string `json:"evidence_meta,omitempty"`
}

// ReadOnlyConnector fetches official entitlement and usage snapshots.
// It is strictly read-only and intentionally exposes zero purchase, top-up,
// consume, or mutation methods.
type ReadOnlyConnector interface {
	FetchEntitlements(ctx context.Context, auth ConnectorAuth) (ConnectorResult, error)
}

// HTTPReadOnlyConnector implements ReadOnlyConnector over HTTPS GET
// (allowing plain HTTP strictly on loopback hosts for local testing).
type HTTPReadOnlyConnector struct {
	Client  *http.Client
	Now     func() time.Time
	MaxBody int64
}

type connectorPayload struct {
	EffectiveAt  *time.Time              `json:"effective_at,omitempty"`
	Source       string                  `json:"source,omitempty"`
	Entitlements []connectorPayloadEntry `json:"entitlements"`
}

type connectorPayloadEntry struct {
	ID                string            `json:"id"`
	Provider          string            `json:"provider"`
	Product           string            `json:"product"`
	PlanName          string            `json:"plan_name"`
	EntryType         EntryType         `json:"entry_type"`
	VerificationState VerificationState `json:"verification_state"`
	BillingEntity     string            `json:"billing_entity"`
	PaymentModel      string            `json:"payment_model"`
	PrepaidActive     bool              `json:"prepaid_active"`
	QuotaPoolID       string            `json:"quota_pool_id"`
	RemainingUnits    *int64            `json:"remaining_units"`
	UnitName          string            `json:"unit_name"`
	ExpiresAt         *time.Time        `json:"expires_at,omitempty"`
	EffectiveAt       *time.Time        `json:"effective_at,omitempty"`
	Notes             string            `json:"notes,omitempty"`
	EvidenceMeta      map[string]string `json:"evidence_meta,omitempty"`
}

// FetchEntitlements issues a strictly read-only GET request after enforcing
// explicit authorization and HTTPS/loopback endpoint checks.
// If the response omits remaining_units for an entry, RemainingUnits stays nil
// (unknown) and is never fabricated as 0 or unlimited.
func (c *HTTPReadOnlyConnector) FetchEntitlements(ctx context.Context, auth ConnectorAuth) (ConnectorResult, error) {
	if !auth.ExplicitlyAuthorized {
		return ConnectorResult{}, ErrNotAuthorized
	}
	u, err := validateEndpointURL(auth.SourceURL)
	if err != nil {
		return ConnectorResult{}, err
	}

	nowFn := c.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	maxBody := c.MaxBody
	if maxBody <= 0 {
		maxBody = maxConnectorBodyBytes
	}

	client := c.httpClient(u)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ConnectorResult{}, fmt.Errorf("%w: %v", ErrInvalidSourceURL, err)
	}
	req.Header.Set("Accept", "application/json")
	if auth.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+auth.BearerToken)
	}
	for k, v := range auth.Headers {
		if strings.EqualFold(k, "Host") {
			continue
		}
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return ConnectorResult{}, fmt.Errorf("sect: read-only fetch failed: %w", err)
	}
	defer resp.Body.Close()

	fetchedAt := nowFn().UTC()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return ConnectorResult{}, fmt.Errorf("sect: failed reading response body: %w", err)
	}
	if int64(len(body)) > maxBody {
		return ConnectorResult{}, fmt.Errorf("%w: response exceeds %d bytes", ErrMalformedPayload, maxBody)
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ConnectorResult{}, fmt.Errorf("%w: HTTP %d", ErrConnectorAuth, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ConnectorResult{}, fmt.Errorf("%w: HTTP %d", ErrUpstreamStatus, resp.StatusCode)
	}

	var payload connectorPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return ConnectorResult{}, fmt.Errorf("%w: %v", ErrMalformedPayload, err)
	}

	sanitizedURL := sanitizeSourceURL(u)
	source := auth.SourceName
	if source == "" {
		source = payload.Source
	}
	if source == "" {
		source = sanitizedURL
	}

	rawHashBytes := sha256.Sum256(body)
	rawSHA := hex.EncodeToString(rawHashBytes[:])

	topEffectiveAt := fetchedAt
	topEffectiveSource := "fetched_at"
	if payload.EffectiveAt != nil && !payload.EffectiveAt.IsZero() {
		topEffectiveAt = payload.EffectiveAt.UTC()
		topEffectiveSource = "payload"
	}

	baseMeta := map[string]string{
		"source_url":          sanitizedURL,
		"raw_sha256":          rawSHA,
		"http_status":         strconv.Itoa(resp.StatusCode),
		"fetched_at":          fetchedAt.Format(time.RFC3339Nano),
		"effective_at_source": topEffectiveSource,
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		baseMeta["content_type"] = ct
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		baseMeta["etag"] = etag
	}
	if reqID := resp.Header.Get("X-Request-Id"); reqID != "" {
		baseMeta["request_id"] = reqID
	}

	ents := make([]Entitlement, 0, len(payload.Entitlements))
	for _, item := range payload.Entitlements {
		itemEffective := topEffectiveAt
		itemEffectiveSource := topEffectiveSource
		if item.EffectiveAt != nil && !item.EffectiveAt.IsZero() {
			itemEffective = item.EffectiveAt.UTC()
			itemEffectiveSource = "payload_item"
		}

		meta := cloneStringMap(baseMeta)
		meta["effective_at_source"] = itemEffectiveSource
		for k, v := range item.EvidenceMeta {
			if isSensitiveMetaKey(k) {
				continue
			}
			meta[k] = v
		}

		var rem *int64
		if item.RemainingUnits != nil {
			v := *item.RemainingUnits
			rem = &v
			meta["balance_present"] = "true"
		} else {
			meta["balance_present"] = "false"
		}

		vs := item.VerificationState
		if vs == "" {
			if rem != nil {
				vs = VerifyVerifiedLive
			} else {
				vs = VerifyUnknown
			}
		}
		// Never mark an entry as verified_live when balance is unknown.
		if rem == nil && vs == VerifyVerifiedLive {
			vs = VerifyUnknown
		}

		var exp *time.Time
		if item.ExpiresAt != nil && !item.ExpiresAt.IsZero() {
			t := item.ExpiresAt.UTC()
			exp = &t
		}

		fAt := fetchedAt
		eAt := itemEffective
		ents = append(ents, Entitlement{
			ID:                item.ID,
			Provider:          item.Provider,
			Product:           item.Product,
			PlanName:          item.PlanName,
			EntryType:         item.EntryType,
			VerificationState: vs,
			BillingEntity:     item.BillingEntity,
			PaymentModel:      item.PaymentModel,
			PrepaidActive:     item.PrepaidActive,
			QuotaPoolID:       item.QuotaPoolID,
			RemainingUnits:    rem,
			UnitName:          item.UnitName,
			ExpiresAt:         exp,
			EvidenceAt:        eAt,
			Source:            source,
			FetchedAt:         &fAt,
			EffectiveAt:       &eAt,
			EvidenceMeta:      meta,
			Notes:             item.Notes,
			UpdatedAt:         fetchedAt,
		})
	}

	return ConnectorResult{
		Source:       source,
		FetchedAt:    fetchedAt,
		EffectiveAt:  topEffectiveAt,
		RawSHA256:    rawSHA,
		HTTPStatus:   resp.StatusCode,
		Entitlements: ents,
		EvidenceMeta: baseMeta,
	}, nil
}

func (c *HTTPReadOnlyConnector) httpClient(origin *url.URL) *http.Client {
	var base http.Client
	if c.Client != nil {
		base = *c.Client
	}
	if base.Timeout == 0 {
		base.Timeout = defaultConnectorTimeout
	}
	// Refuse cross-origin or HTTPS-downgrade redirects to protect authorization headers.
	origCheck := base.CheckRedirect
	base.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if _, err := validateEndpointURL(req.URL.String()); err != nil {
			return err
		}
		if !strings.EqualFold(req.URL.Scheme, origin.Scheme) || !strings.EqualFold(req.URL.Host, origin.Host) {
			return fmt.Errorf("%w: cross-origin redirect denied", ErrInvalidSourceURL)
		}
		if origCheck != nil {
			return origCheck(req, via)
		}
		if len(via) >= 5 {
			return errors.New("sect: stopped after 5 redirects")
		}
		return nil
	}
	return &base
}

// ExpiringQuotaReminder is a read-only notification for a quota pool nearing expiry.
// NeverAutoConsume is always true: Linyan only reminds the user and never auto-spends.
type ExpiringQuotaReminder struct {
	EntitlementID    string        `json:"entitlement_id"`
	Provider         string        `json:"provider"`
	Product          string        `json:"product"`
	QuotaPoolID      string        `json:"quota_pool_id"`
	RemainingUnits   *int64        `json:"remaining_units"`
	UnitName         string        `json:"unit_name,omitempty"`
	ExpiresAt        time.Time     `json:"expires_at"`
	RemainingTime    time.Duration `json:"remaining_time"`
	NeverAutoConsume bool          `json:"never_auto_consume"`
	Message          string        `json:"message"`
}

// FindExpiringQuotas returns soon-to-expire quota pools expiring within (0, within]
// relative to now. Already-expired pools and pools with known zero remaining units
// are omitted; pools with unknown (nil) remaining units are included honestly.
// Returned reminders always set NeverAutoConsume=true and never trigger consumption.
func FindExpiringQuotas(ents []Entitlement, now time.Time, within time.Duration) []ExpiringQuotaReminder {
	if within <= 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	var reminders []ExpiringQuotaReminder
	for _, e := range ents {
		if e.ExpiresAt == nil || e.ExpiresAt.IsZero() {
			continue
		}
		exp := e.ExpiresAt.UTC()
		remTime := exp.Sub(now)
		if remTime <= 0 || remTime > within {
			continue
		}
		if e.RemainingUnits != nil && *e.RemainingUnits <= 0 {
			continue
		}

		var remCopy *int64
		var msg string
		if e.RemainingUnits == nil {
			msg = fmt.Sprintf(
				"%s / %s（池 %s）将于 %s 到期（剩余 %s），实时余额未知；仅作提醒，不会自动消耗。",
				e.Provider, e.Product, e.QuotaPoolID, exp.Format(time.RFC3339), remTime.Round(time.Minute),
			)
		} else {
			v := *e.RemainingUnits
			remCopy = &v
			unit := e.UnitName
			if unit == "" {
				unit = "units"
			}
			msg = fmt.Sprintf(
				"%s / %s（池 %s）剩余 %d %s 将于 %s 到期（剩余 %s）；仅作提醒，不会自动消耗。",
				e.Provider, e.Product, e.QuotaPoolID, v, unit, exp.Format(time.RFC3339), remTime.Round(time.Minute),
			)
		}

		reminders = append(reminders, ExpiringQuotaReminder{
			EntitlementID:    e.ID,
			Provider:         e.Provider,
			Product:          e.Product,
			QuotaPoolID:      e.QuotaPoolID,
			RemainingUnits:   remCopy,
			UnitName:         e.UnitName,
			ExpiresAt:        exp,
			RemainingTime:    remTime,
			NeverAutoConsume: true,
			Message:          msg,
		})
	}

	sort.Slice(reminders, func(i, j int) bool {
		if !reminders[i].ExpiresAt.Equal(reminders[j].ExpiresAt) {
			return reminders[i].ExpiresAt.Before(reminders[j].ExpiresAt)
		}
		return reminders[i].EntitlementID < reminders[j].EntitlementID
	})
	return reminders
}

func validateEndpointURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, ErrMissingSourceURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSourceURL, err)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are forbidden", ErrInvalidSourceURL)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: empty host", ErrInvalidSourceURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u, nil
	case "http":
		if isLoopbackHost(host) {
			return u, nil
		}
		return nil, fmt.Errorf("%w: %s", ErrInsecureEndpoint, host)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidSourceURL, u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sanitizeSourceURL(u *url.URL) string {
	clean := url.URL{
		Scheme: strings.ToLower(u.Scheme),
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func isSensitiveMetaKey(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "token") ||
		strings.Contains(lk, "secret") ||
		strings.Contains(lk, "password") ||
		strings.Contains(lk, "authorization") ||
		strings.Contains(lk, "api_key") ||
		strings.Contains(lk, "apikey")
}
