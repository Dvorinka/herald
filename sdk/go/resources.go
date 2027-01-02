package herald

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Resource types and methods covering the rest of the /v1 contract.
// Every path verified against api/openapi.yaml.

// --- Inbound ---

type InboundSummary struct {
	ID             string            `json:"id"`
	Status         string            `json:"status"`
	Source         string            `json:"source,omitempty"`
	From           string            `json:"from"`
	To             []string          `json:"to,omitempty"`
	CC             []string          `json:"cc,omitempty"`
	Recipients     []string          `json:"recipients,omitempty"`
	Subject        string            `json:"subject"`
	Date           *time.Time        `json:"date,omitempty"`
	SizeBytes      int               `json:"size_bytes,omitempty"`
	ReceivedAt     time.Time         `json:"received_at,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	MessageID      string            `json:"message_id,omitempty"`
	InReplyTo      string            `json:"in_reply_to,omitempty"`
	ReferenceIDs   []string          `json:"reference_ids,omitempty"`
	RepliedEmailID *string           `json:"replied_email_id,omitempty"`
	SHA256         string            `json:"sha256,omitempty"`
	Text           string            `json:"text,omitempty"`
	HTML           string            `json:"html,omitempty"`
	Parts          []json.RawMessage `json:"parts,omitempty"`
	Headers        []json.RawMessage `json:"headers,omitempty"`
	Auth           json.RawMessage   `json:"auth,omitempty"`
	Verdicts       json.RawMessage   `json:"verdicts,omitempty"`
	RawPresent     bool              `json:"raw_present,omitempty"`
}

type InboundList struct {
	Data       []InboundSummary `json:"data"`
	NextCursor *string          `json:"next_cursor"`
}

func (c *Client) ListInbound(ctx context.Context, params url.Values) (InboundList, error) {
	var out InboundList
	err := c.do(ctx, http.MethodGet, "/v1/inbound"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) GetInbound(ctx context.Context, id string) (InboundSummary, error) {
	var out InboundSummary
	err := c.do(ctx, http.MethodGet, "/v1/inbound/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

// GetInboundRaw returns the stored RFC 822 message byte-identical
// (GET /v1/inbound/{id}/raw).
func (c *Client) GetInboundRaw(ctx context.Context, id string) ([]byte, error) {
	return c.getBytes(ctx, "/v1/inbound/"+url.PathEscape(id)+"/raw")
}

// GetInboundAttachment returns a decoded attachment part of a stored inbound
// message (GET /v1/inbound/{id}/attachments/{part}).
func (c *Client) GetInboundAttachment(ctx context.Context, id, part string) ([]byte, error) {
	return c.getBytes(ctx, "/v1/inbound/"+url.PathEscape(id)+"/attachments/"+url.PathEscape(part))
}

func (c *Client) GetEmailAttachment(ctx context.Context, id string, index int) ([]byte, error) {
	return c.getBytes(ctx, "/v1/emails/"+url.PathEscape(id)+"/attachments/"+strconv.Itoa(index))
}

func (c *Client) getBytes(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	if c.Project != "" {
		req.Header.Set("Herald-Project", c.Project)
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var wrap struct {
			Error Error `json:"error"`
		}
		_ = json.Unmarshal(data, &wrap)
		wrap.Error.Status = resp.StatusCode
		return nil, &wrap.Error
	}
	return data, nil
}

func (c *Client) ReprocessInbound(ctx context.Context, id string) (InboundSummary, error) {
	var out InboundSummary
	err := c.do(ctx, http.MethodPost, "/v1/inbound/"+url.PathEscape(id)+"/reprocess", nil, nil, &out)
	return out, err
}

type InboundSource struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Type           string     `json:"type"`
	DomainID       *string    `json:"domain_id"`
	Enabled        bool       `json:"enabled"`
	Host           *string    `json:"host"`
	Port           *int       `json:"port"`
	Username       *string    `json:"username"`
	CredentialsSet bool       `json:"credentials_set"`
	TokenPrefix    *string    `json:"token_prefix"`
	Cursor         string     `json:"cursor"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type InboundSourceList struct {
	Data []InboundSource `json:"data"`
}
type CreateInboundSourceResponse struct {
	InboundSource
	Token *string `json:"token"`
}
type InboundSourceTokenResponse struct {
	Token       string `json:"token"`
	TokenPrefix string `json:"token_prefix"`
}

type InboundSourceTestResult struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Detail    string `json:"detail,omitempty"`
}

func (c *Client) ListInboundSources(ctx context.Context) (InboundSourceList, error) {
	var out InboundSourceList
	err := c.do(ctx, http.MethodGet, "/v1/inbound-sources", nil, nil, &out)
	return out, err
}

func (c *Client) GetInboundSource(ctx context.Context, id string) (InboundSource, error) {
	var out InboundSource
	err := c.do(ctx, http.MethodGet, "/v1/inbound-sources/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) CreateInboundSource(ctx context.Context, req map[string]any) (CreateInboundSourceResponse, error) {
	var out CreateInboundSourceResponse
	err := c.do(ctx, http.MethodPost, "/v1/inbound-sources", req, nil, &out)
	return out, err
}

func (c *Client) UpdateInboundSource(ctx context.Context, id string, req map[string]any) (InboundSource, error) {
	var out InboundSource
	err := c.do(ctx, http.MethodPatch, "/v1/inbound-sources/"+url.PathEscape(id), req, nil, &out)
	return out, err
}

func (c *Client) DeleteInboundSource(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/inbound-sources/"+url.PathEscape(id), nil, nil, nil)
}

func (c *Client) RotateInboundSourceToken(ctx context.Context, id string) (InboundSourceTokenResponse, error) {
	var out InboundSourceTokenResponse
	err := c.do(ctx, http.MethodPost, "/v1/inbound-sources/"+url.PathEscape(id)+"/rotate-token", nil, nil, &out)
	return out, err
}

// TestInboundSource probes an SES inbound source's S3 bucket access.
func (c *Client) TestInboundSource(ctx context.Context, id string) (InboundSourceTestResult, error) {
	var out InboundSourceTestResult
	err := c.do(ctx, http.MethodPost, "/v1/inbound-sources/"+url.PathEscape(id)+"/test", nil, nil, &out)
	return out, err
}

// --- Inbound addresses ---

type InboundAddress struct {
	ID        string     `json:"id"`
	Address   string     `json:"address"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Expired   bool       `json:"expired"`
}

type InboundAddressList struct {
	Data []InboundAddress `json:"data"`
}

type CreateInboundAddressRequest struct {
	Address   string `json:"address,omitempty"`
	Domain    string `json:"domain,omitempty"`
	ExpiresIn *int   `json:"expires_in,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

func (c *Client) ListInboundAddresses(ctx context.Context) (InboundAddressList, error) {
	var out InboundAddressList
	err := c.do(ctx, http.MethodGet, "/v1/inbound-addresses", nil, nil, &out)
	return out, err
}

func (c *Client) GetInboundAddress(ctx context.Context, id string) (InboundAddress, error) {
	var out InboundAddress
	err := c.do(ctx, http.MethodGet, "/v1/inbound-addresses/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) CreateInboundAddress(ctx context.Context, req CreateInboundAddressRequest) (InboundAddress, error) {
	var out InboundAddress
	err := c.do(ctx, http.MethodPost, "/v1/inbound-addresses", req, nil, &out)
	return out, err
}

func (c *Client) DeleteInboundAddress(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/inbound-addresses/"+url.PathEscape(id), nil, nil, nil)
}

// --- Domains ---

type Domain struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type DomainList struct {
	Data []Domain `json:"data"`
}

type CreateDomainRequest struct {
	Name          string   `json:"name"`
	Provider      string   `json:"provider,omitempty"`
	ProviderID    string   `json:"provider_id,omitempty"`
	ProviderChain []string `json:"provider_chain,omitempty"`
	Region        string   `json:"region,omitempty"`
	Sending       *bool    `json:"sending,omitempty"`
	Receiving     *bool    `json:"receiving,omitempty"`
}

type UpdateDomainRequest struct {
	ProviderID    *string   `json:"provider_id,omitempty"`
	ProviderChain *[]string `json:"provider_chain,omitempty"`
	Sending       *bool     `json:"sending,omitempty"`
	Receiving     *bool     `json:"receiving,omitempty"`
	MTASTSMode    *string   `json:"mta_sts_mode,omitempty"`
}

func (c *Client) ListDomains(ctx context.Context) (DomainList, error) {
	var out DomainList
	err := c.do(ctx, http.MethodGet, "/v1/domains", nil, nil, &out)
	return out, err
}

func (c *Client) CreateDomain(ctx context.Context, req CreateDomainRequest) (Domain, error) {
	var out Domain
	err := c.do(ctx, http.MethodPost, "/v1/domains", req, nil, &out)
	return out, err
}

func (c *Client) UpdateDomain(ctx context.Context, id string, req UpdateDomainRequest) (Domain, error) {
	var out Domain
	err := c.do(ctx, http.MethodPatch, "/v1/domains/"+url.PathEscape(id), req, nil, &out)
	return out, err
}

func (c *Client) DeleteDomain(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/domains/"+url.PathEscape(id), nil, nil, nil)
}

type DomainRecords struct {
	Domain       Domain            `json:"domain"`
	Records      []json.RawMessage `json:"records"`
	Instructions []string          `json:"instructions"`
}

func (c *Client) GetDomainRecords(ctx context.Context, id string) (DomainRecords, error) {
	var out DomainRecords
	err := c.do(ctx, http.MethodGet, "/v1/domains/"+url.PathEscape(id)+"/records", nil, nil, &out)
	return out, err
}

func (c *Client) VerifyDomain(ctx context.Context, id string) (DomainRecords, error) {
	var out DomainRecords
	err := c.do(ctx, http.MethodPost, "/v1/domains/"+url.PathEscape(id)+"/verify", nil, nil, &out)
	return out, err
}

type DomainHealthCheck struct {
	ID              string   `json:"id"`
	DomainID        string   `json:"domain_id"`
	RecordsFound    *int     `json:"records_found"`
	RecordsRequired int      `json:"records_required"`
	DNSDrift        bool     `json:"dns_drift"`
	Blocklisted     []string `json:"blocklisted"`
}

type DomainHealthCheckList struct {
	Data       []DomainHealthCheck `json:"data"`
	NextCursor *string             `json:"next_cursor"`
}

// GetDomainHealthHistory is GET /v1/domains/{id}/health-history (the spec
// has no /health path).
func (c *Client) GetDomainHealthHistory(ctx context.Context, id string, params url.Values) (DomainHealthCheckList, error) {
	var out DomainHealthCheckList
	err := c.do(ctx, http.MethodGet, "/v1/domains/"+url.PathEscape(id)+"/health-history"+query(params), nil, nil, &out)
	return out, err
}

// --- Suppressions ---

type Suppression struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Address   string    `json:"address"`
	Domain    string    `json:"domain"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

type SuppressionList struct {
	Data       []Suppression  `json:"data"`
	NextCursor *string        `json:"next_cursor"`
	TypeCounts map[string]int `json:"type_counts"`
}

type CreateSuppressionRequest struct {
	Type    string `json:"type,omitempty"`
	Address string `json:"address,omitempty"`
	Domain  string `json:"domain,omitempty"`
	Reason  string `json:"reason"`
	Notes   string `json:"notes,omitempty"`
}

func (c *Client) ListSuppressions(ctx context.Context, params url.Values) (SuppressionList, error) {
	var out SuppressionList
	err := c.do(ctx, http.MethodGet, "/v1/suppressions"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) CreateSuppression(ctx context.Context, req CreateSuppressionRequest) (Suppression, error) {
	var out Suppression
	err := c.do(ctx, http.MethodPost, "/v1/suppressions", req, nil, &out)
	return out, err
}

func (c *Client) DeleteSuppression(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/suppressions/"+url.PathEscape(id), nil, nil, nil)
}

// --- Webhooks ---

type WebhookEndpoint struct {
	ID                 string     `json:"id"`
	URL                string     `json:"url"`
	Description        string     `json:"description,omitempty"`
	Events             []string   `json:"events"`
	InboundInclude     []string   `json:"inbound_include,omitempty"`
	PayloadFormat      string     `json:"payload_format,omitempty"`
	CustomHeaderNames  []string   `json:"custom_header_names,omitempty"`
	Status             string     `json:"status"`
	OldSecretExpiresAt *time.Time `json:"old_secret_expires_at,omitempty"`
}

type WebhookEndpointList struct {
	Data []WebhookEndpoint `json:"data"`
}

type CreateWebhookEndpointRequest struct {
	URL            string            `json:"url"`
	Events         []string          `json:"events"`
	Description    string            `json:"description,omitempty"`
	InboundInclude []string          `json:"inbound_include,omitempty"`
	PayloadFormat  string            `json:"payload_format,omitempty"`
	CustomHeaders  map[string]string `json:"custom_headers,omitempty"`
}

type UpdateWebhookEndpointRequest struct {
	URL            *string            `json:"url,omitempty"`
	Events         *[]string          `json:"events,omitempty"`
	Description    *string            `json:"description,omitempty"`
	InboundInclude *[]string          `json:"inbound_include,omitempty"`
	PayloadFormat  *string            `json:"payload_format,omitempty"`
	CustomHeaders  *map[string]string `json:"custom_headers,omitempty"`
}

type RotateWebhookSecretResponse struct {
	Secret string `json:"secret"`
}

func (c *Client) ListWebhooks(ctx context.Context) (WebhookEndpointList, error) {
	var out WebhookEndpointList
	err := c.do(ctx, http.MethodGet, "/v1/webhook-endpoints", nil, nil, &out)
	return out, err
}

// CreateWebhookEndpointResponse is POST /v1/webhook-endpoints' result:
// the endpoint plus its signing secret, returned only on creation.
type CreateWebhookEndpointResponse struct {
	WebhookEndpoint
	Secret string `json:"secret"`
}

func (c *Client) CreateWebhook(ctx context.Context, req CreateWebhookEndpointRequest) (CreateWebhookEndpointResponse, error) {
	var out CreateWebhookEndpointResponse
	err := c.do(ctx, http.MethodPost, "/v1/webhook-endpoints", req, nil, &out)
	return out, err
}

func (c *Client) UpdateWebhook(ctx context.Context, id string, req UpdateWebhookEndpointRequest) (WebhookEndpoint, error) {
	var out WebhookEndpoint
	err := c.do(ctx, http.MethodPatch, "/v1/webhook-endpoints/"+url.PathEscape(id), req, nil, &out)
	return out, err
}

func (c *Client) RotateWebhookSecret(ctx context.Context, id string) (RotateWebhookSecretResponse, error) {
	var out RotateWebhookSecretResponse
	err := c.do(ctx, http.MethodPost, "/v1/webhook-endpoints/"+url.PathEscape(id)+"/rotate-secret", nil, nil, &out)
	return out, err
}

func (c *Client) DeleteWebhook(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/webhook-endpoints/"+url.PathEscape(id), nil, nil, nil)
}

type WebhookDelivery struct {
	ID         string `json:"id"`
	EndpointID string `json:"endpoint_id"`
	EventType  string `json:"event_type"`
	Status     string `json:"status"`
}

type WebhookDeliveryList struct {
	Data       []WebhookDelivery `json:"data"`
	NextCursor *string           `json:"next_cursor"`
}

func (c *Client) ListWebhookDeliveries(ctx context.Context, endpointID string, params url.Values) (WebhookDeliveryList, error) {
	var out WebhookDeliveryList
	err := c.do(ctx, http.MethodGet, "/v1/webhook-endpoints/"+url.PathEscape(endpointID)+"/deliveries"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) ReplayWebhookDelivery(ctx context.Context, id string) (WebhookDelivery, error) {
	var out WebhookDelivery
	err := c.do(ctx, http.MethodPost, "/v1/webhook-deliveries/"+url.PathEscape(id)+"/replay", nil, nil, &out)
	return out, err
}

// --- Templates ---

type TemplateSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	Subject string `json:"subject"`
}

type TemplateList struct {
	Data []TemplateSummary `json:"data"`
}

type CreateTemplateRequest struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
	HTML    string `json:"html,omitempty"`
	Text    string `json:"text,omitempty"`
}

func (c *Client) ListTemplates(ctx context.Context) (TemplateList, error) {
	var out TemplateList
	err := c.do(ctx, http.MethodGet, "/v1/templates", nil, nil, &out)
	return out, err
}

func (c *Client) CreateTemplate(ctx context.Context, req CreateTemplateRequest) (TemplateSummary, error) {
	var out TemplateSummary
	err := c.do(ctx, http.MethodPost, "/v1/templates", req, nil, &out)
	return out, err
}

type PreviewTemplateRequest struct {
	Variables map[string]any `json:"variables,omitempty"`
	Version   *int           `json:"version,omitempty"`
}

type RenderedTemplate struct {
	Subject   string         `json:"subject"`
	HTML      string         `json:"html"`
	Text      string         `json:"text"`
	Variables map[string]any `json:"variables"`
}

func (c *Client) PreviewTemplate(ctx context.Context, id string, req PreviewTemplateRequest) (RenderedTemplate, error) {
	var out RenderedTemplate
	err := c.do(ctx, http.MethodPost, "/v1/templates/"+url.PathEscape(id)+"/preview", req, nil, &out)
	return out, err
}

// --- Contacts & broadcasts ---

type Contact struct {
	ID           string         `json:"id"`
	EmailAddress string         `json:"email_address"`
	Properties   map[string]any `json:"properties"`
}

type ContactList struct {
	Data       []Contact `json:"data"`
	NextCursor *string   `json:"next_cursor"`
}

type CreateContactRequest struct {
	EmailAddress string         `json:"email_address"`
	Properties   map[string]any `json:"properties,omitempty"`
}

func (c *Client) ListContacts(ctx context.Context, params url.Values) (ContactList, error) {
	var out ContactList
	err := c.do(ctx, http.MethodGet, "/v1/contacts"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) CreateContact(ctx context.Context, req CreateContactRequest) (Contact, error) {
	var out Contact
	err := c.do(ctx, http.MethodPost, "/v1/contacts", req, nil, &out)
	return out, err
}

func (c *Client) DeleteContact(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/contacts/"+url.PathEscape(id), nil, nil, nil)
}

// BroadcastUTM tags the links of a broadcast for web analytics.
type BroadcastUTM struct {
	Source   string `json:"source,omitempty"`
	Medium   string `json:"medium,omitempty"`
	Campaign string `json:"campaign,omitempty"`
}

type Broadcast struct {
	ID                 string        `json:"id"`
	Name               string        `json:"name"`
	TemplateID         string        `json:"template_id"`
	From               string        `json:"from"`
	SegmentID          *string       `json:"segment_id"`
	TopicID            *string       `json:"topic_id"`
	Status             string        `json:"status"`
	Warning            *string       `json:"warning"`
	PauseReason        *string       `json:"pause_reason"`
	ScheduledAt        *string       `json:"scheduled_at"`
	UTM                *BroadcastUTM `json:"utm"`
	ThrottlePerHour    *int          `json:"throttle_per_hour"`
	RecipientCount     int           `json:"recipient_count"`
	SuppressedCount    int           `json:"suppressed_count"`
	FailedCount        int           `json:"failed_count"`
	PendingCount       int           `json:"pending_count"`
	SentCount          int           `json:"sent_count"`
	DeliveredCount     int           `json:"delivered_count"`
	BouncedCount       int           `json:"bounced_count"`
	ComplainedCount    int           `json:"complained_count"`
	UnsubscribedCount  int           `json:"unsubscribed_count"`
	UniqueOpenedCount  int           `json:"unique_opened_count"`
	UniqueClickedCount int           `json:"unique_clicked_count"`
	CreatedAt          time.Time     `json:"created_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
}

type CreateBroadcastRequest struct {
	Name            string        `json:"name"`
	TemplateID      string        `json:"template_id"`
	From            string        `json:"from"`
	SegmentID       string        `json:"segment_id,omitempty"`
	TopicID         string        `json:"topic_id,omitempty"`
	ScheduledAt     string        `json:"scheduled_at,omitempty"`
	UTM             *BroadcastUTM `json:"utm,omitempty"`
	ThrottlePerHour *int          `json:"throttle_per_hour,omitempty"`
}

// UpdateBroadcastRequest holds the draft fields to change, by JSON name. A nil
// value clears an optional field; a field left out keeps its value.
type UpdateBroadcastRequest map[string]any

type CampaignCheck struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

type BroadcastPreflight struct {
	Ready    bool `json:"ready"`
	Audience struct {
		Matched         int `json:"matched"`
		Deliverable     int `json:"deliverable"`
		Suppressed      int `json:"suppressed"`
		Unsubscribed    int `json:"unsubscribed"`
		FrequencyCapped int `json:"frequency_capped"`
		RoleAddresses   int `json:"role_addresses"`
	} `json:"audience"`
	Checks []CampaignCheck `json:"checks"`
	Sample *struct {
		Subject string  `json:"subject"`
		HTML    *string `json:"html"`
		Text    *string `json:"text"`
	} `json:"sample"`
}

type BroadcastInsights struct {
	Bucket   string `json:"bucket"`
	Timeline []struct {
		Start     time.Time `json:"start"`
		Delivered int       `json:"delivered"`
		Opened    int       `json:"opened"`
		Clicked   int       `json:"clicked"`
	} `json:"timeline"`
	Links []struct {
		URL          string `json:"url"`
		Clicks       int    `json:"clicks"`
		UniqueClicks int    `json:"unique_clicks"`
	} `json:"links"`
	Domains []struct {
		Domain     string `json:"domain"`
		Sent       int    `json:"sent"`
		Delivered  int    `json:"delivered"`
		Bounced    int    `json:"bounced"`
		Complained int    `json:"complained"`
		Opened     int    `json:"opened"`
	} `json:"domains"`
	Skipped []struct {
		Reason string `json:"reason"`
		Count  int    `json:"count"`
	} `json:"skipped"`
	BotEvents       int  `json:"bot_events"`
	TrackingEnabled bool `json:"tracking_enabled"`
}

type TestBroadcastResult struct {
	Data []struct {
		To      string `json:"to"`
		EmailID string `json:"email_id"`
		Status  string `json:"status"`
	} `json:"data"`
}

type BroadcastList struct {
	Data []Broadcast `json:"data"`
}

func (c *Client) ListBroadcasts(ctx context.Context) (BroadcastList, error) {
	var out BroadcastList
	err := c.do(ctx, http.MethodGet, "/v1/broadcasts", nil, nil, &out)
	return out, err
}

func (c *Client) GetBroadcast(ctx context.Context, id string) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodGet, "/v1/broadcasts/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) CreateBroadcast(ctx context.Context, req CreateBroadcastRequest) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodPost, "/v1/broadcasts", req, nil, &out)
	return out, err
}

// UpdateBroadcast changes a broadcast that has not started.
func (c *Client) UpdateBroadcast(ctx context.Context, id string, req UpdateBroadcastRequest) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodPatch, "/v1/broadcasts/"+url.PathEscape(id), req, nil, &out)
	return out, err
}

// PreflightBroadcast reports who a broadcast would reach and every campaign check. It sends nothing.
func (c *Client) PreflightBroadcast(ctx context.Context, id string) (BroadcastPreflight, error) {
	var out BroadcastPreflight
	err := c.do(ctx, http.MethodGet, "/v1/broadcasts/"+url.PathEscape(id)+"/preflight", nil, nil, &out)
	return out, err
}

func (c *Client) GetBroadcastInsights(ctx context.Context, id string) (BroadcastInsights, error) {
	var out BroadcastInsights
	err := c.do(ctx, http.MethodGet, "/v1/broadcasts/"+url.PathEscape(id)+"/insights", nil, nil, &out)
	return out, err
}

// TestBroadcast sends the rendered broadcast to the given addresses only.
func (c *Client) TestBroadcast(ctx context.Context, id string, to []string) (TestBroadcastResult, error) {
	var out TestBroadcastResult
	err := c.do(ctx, http.MethodPost, "/v1/broadcasts/"+url.PathEscape(id)+"/test", map[string]any{"to": to}, nil, &out)
	return out, err
}

// StartBroadcast sends a draft to its real audience.
func (c *Client) StartBroadcast(ctx context.Context, id string) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodPost, "/v1/broadcasts/"+url.PathEscape(id)+"/start", map[string]any{}, nil, &out)
	return out, err
}

// PauseBroadcast holds the recipients that have not been queued yet.
func (c *Client) PauseBroadcast(ctx context.Context, id string) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodPost, "/v1/broadcasts/"+url.PathEscape(id)+"/pause", map[string]any{}, nil, &out)
	return out, err
}

// ResumeBroadcast continues a paused broadcast.
func (c *Client) ResumeBroadcast(ctx context.Context, id string) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodPost, "/v1/broadcasts/"+url.PathEscape(id)+"/resume", map[string]any{}, nil, &out)
	return out, err
}

// CancelBroadcast stops a broadcast for good.
func (c *Client) CancelBroadcast(ctx context.Context, id string) (Broadcast, error) {
	var out Broadcast
	err := c.do(ctx, http.MethodPost, "/v1/broadcasts/"+url.PathEscape(id)+"/cancel", map[string]any{}, nil, &out)
	return out, err
}

// CampaignSettings is the sender identity and protection every broadcast of a project uses.
type CampaignSettings struct {
	LegalName       string `json:"legal_name"`
	PostalAddress   string `json:"postal_address"`
	PrivacyURL      string `json:"privacy_url"`
	Locale          string `json:"locale"`
	FrequencyCap    int    `json:"frequency_cap"`
	FrequencyDays   int    `json:"frequency_days"`
	AutoFooter      bool   `json:"auto_footer"`
	ReputationGuard bool   `json:"reputation_guard"`
	RequireChecks   bool   `json:"require_checks"`
}

type CampaignSettingsUpdate struct {
	LegalName       *string `json:"legal_name,omitempty"`
	PostalAddress   *string `json:"postal_address,omitempty"`
	PrivacyURL      *string `json:"privacy_url,omitempty"`
	Locale          *string `json:"locale,omitempty"`
	FrequencyCap    *int    `json:"frequency_cap,omitempty"`
	FrequencyDays   *int    `json:"frequency_days,omitempty"`
	AutoFooter      *bool   `json:"auto_footer,omitempty"`
	ReputationGuard *bool   `json:"reputation_guard,omitempty"`
	RequireChecks   *bool   `json:"require_checks,omitempty"`
}

func (c *Client) GetCampaignSettings(ctx context.Context) (CampaignSettings, error) {
	var out CampaignSettings
	err := c.do(ctx, http.MethodGet, "/v1/settings/campaigns", nil, nil, &out)
	return out, err
}

func (c *Client) UpdateCampaignSettings(ctx context.Context, req CampaignSettingsUpdate) (CampaignSettings, error) {
	var out CampaignSettings
	err := c.do(ctx, http.MethodPatch, "/v1/settings/campaigns", req, nil, &out)
	return out, err
}

// UsageLimits are the project's monthly email cap, daily SMS/voice caps and
// monthly usage alert percentage (all 0 mean disabled / instance default).
type UsageLimits struct {
	MonthlyMessageLimit int `json:"monthly_message_limit"`
	SMSDailyLimit       int `json:"sms_daily_limit"`
	VoiceDailyLimit     int `json:"voice_daily_limit"`
	UsageAlertPercent   int `json:"usage_alert_percent"`
}

type UsageLimitsUpdate struct {
	MonthlyMessageLimit *int `json:"monthly_message_limit,omitempty"`
	SMSDailyLimit       *int `json:"sms_daily_limit,omitempty"`
	VoiceDailyLimit     *int `json:"voice_daily_limit,omitempty"`
	UsageAlertPercent   *int `json:"usage_alert_percent,omitempty"`
}

func (c *Client) GetUsageLimits(ctx context.Context) (UsageLimits, error) {
	var out UsageLimits
	err := c.do(ctx, http.MethodGet, "/v1/settings/usage-limits", nil, nil, &out)
	return out, err
}

func (c *Client) UpdateUsageLimits(ctx context.Context, req UsageLimitsUpdate) (UsageLimits, error) {
	var out UsageLimits
	err := c.do(ctx, http.MethodPatch, "/v1/settings/usage-limits", req, nil, &out)
	return out, err
}

// --- Stats, search, audit, providers ---

type RetentionSettings struct {
	InboundDays       int  `json:"inbound_days"`
	OutboundDays      int  `json:"outbound_days"`
	ExpireAttachments bool `json:"expire_attachments"`
}

type RetentionSettingsUpdate struct {
	InboundDays       *int  `json:"inbound_days,omitempty"`
	OutboundDays      *int  `json:"outbound_days,omitempty"`
	ExpireAttachments *bool `json:"expire_attachments,omitempty"`
}

type AlertThresholds struct {
	BounceRate      float64  `json:"bounce_rate"`
	ComplaintRate   float64  `json:"complaint_rate"`
	AlertEmails     []string `json:"alert_emails"`
	AlertWebhookURL string   `json:"alert_webhook_url"`
}

type AlertThresholdsUpdate struct {
	BounceRate      *float64  `json:"bounce_rate,omitempty"`
	ComplaintRate   *float64  `json:"complaint_rate,omitempty"`
	AlertEmails     *[]string `json:"alert_emails,omitempty"`
	AlertWebhookURL *string   `json:"alert_webhook_url,omitempty"`
}

func (c *Client) GetRetentionSettings(ctx context.Context) (RetentionSettings, error) {
	var out RetentionSettings
	err := c.do(ctx, http.MethodGet, "/v1/settings/retention", nil, nil, &out)
	return out, err
}

func (c *Client) UpdateRetentionSettings(ctx context.Context, req RetentionSettingsUpdate) (RetentionSettings, error) {
	var out RetentionSettings
	err := c.do(ctx, http.MethodPatch, "/v1/settings/retention", req, nil, &out)
	return out, err
}

func (c *Client) GetAlertThresholds(ctx context.Context) (AlertThresholds, error) {
	var out AlertThresholds
	err := c.do(ctx, http.MethodGet, "/v1/settings/alert-thresholds", nil, nil, &out)
	return out, err
}

func (c *Client) UpdateAlertThresholds(ctx context.Context, req AlertThresholdsUpdate) (AlertThresholds, error) {
	var out AlertThresholds
	err := c.do(ctx, http.MethodPatch, "/v1/settings/alert-thresholds", req, nil, &out)
	return out, err
}

type SMSStats struct {
	Sent      int64 `json:"sent"`
	Delivered int64 `json:"delivered"`
	Failed    int64 `json:"failed"`
	Segments  int64 `json:"segments"`
	TodaySent int64 `json:"today_sent"`
	DailyCap  int64 `json:"daily_cap"`
}

type VoiceStats struct {
	Dialed      int64 `json:"dialed"`
	Completed   int64 `json:"completed"`
	Failed      int64 `json:"failed"`
	TodayDialed int64 `json:"today_dialed"`
	DailyCap    int64 `json:"daily_cap"`
}

type StatsLimits struct {
	AllowedDestinationPrefixes []string `json:"allowed_destination_prefixes"`
	OrgMonthlyLimit            *int64   `json:"org_monthly_limit"`
	OrgMonthlyUsed             int64    `json:"org_monthly_used"`
}

type Stats struct {
	SMS    *SMSStats    `json:"sms"`
	Voice  *VoiceStats  `json:"voice"`
	Limits *StatsLimits `json:"limits"`

	Range  string          `json:"range"`
	Totals json.RawMessage `json:"totals"`
}

func (c *Client) GetStats(ctx context.Context, params url.Values) (Stats, error) {
	var out Stats
	err := c.do(ctx, http.MethodGet, "/v1/stats"+query(params), nil, nil, &out)
	return out, err
}

type SearchResults struct {
	Emails       []json.RawMessage `json:"emails"`
	Inbound      []json.RawMessage `json:"inbound"`
	Suppressions []json.RawMessage `json:"suppressions"`
	Domains      []json.RawMessage `json:"domains"`
}

func (c *Client) Search(ctx context.Context, q string) (SearchResults, error) {
	var out SearchResults
	params := url.Values{"q": {q}}
	err := c.do(ctx, http.MethodGet, "/v1/search"+query(params), nil, nil, &out)
	return out, err
}

type AuditLogList struct {
	Data       []json.RawMessage `json:"data"`
	NextCursor *string           `json:"next_cursor"`
}

func (c *Client) GetAuditLog(ctx context.Context, params url.Values) (AuditLogList, error) {
	var out AuditLogList
	err := c.do(ctx, http.MethodGet, "/v1/audit-log"+query(params), nil, nil, &out)
	return out, err
}

type Provider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type ProviderList struct {
	Data []Provider `json:"data"`
}

func (c *Client) ListProviders(ctx context.Context) (ProviderList, error) {
	var out ProviderList
	err := c.do(ctx, http.MethodGet, "/v1/providers", nil, nil, &out)
	return out, err
}

// --- SMS & push ---

type SendSMSRequest struct {
	To              string            `json:"to,omitempty"`
	Body            string            `json:"body,omitempty"`
	SenderID        string            `json:"sender_id,omitempty"`
	InReplyTo       string            `json:"in_reply_to,omitempty"`
	MediaURLs       []string          `json:"media_urls,omitempty"`
	IdempotencyKey  string            `json:"idempotency_key,omitempty"`
	Metadata        map[string]any    `json:"metadata,omitempty"`
	ScheduledAt     string            `json:"scheduled_at,omitempty"`
	TemplateID      string            `json:"template_id,omitempty"`
	TemplateVersion *int              `json:"template_version,omitempty"`
	Variables       map[string]string `json:"variables,omitempty"`
}

type SMSMessage struct {
	ID     string `json:"id"`
	To     string `json:"to"`
	Body   string `json:"body"`
	Status string `json:"status"`
}

type SMSMessageList struct {
	Data       []SMSMessage `json:"data"`
	NextCursor *string      `json:"next_cursor"`
}

// SendSMS sends an SMS (POST /v1/sms/messages). The header key takes
// precedence over the body's idempotency_key when both are set.
func (c *Client) SendSMS(ctx context.Context, req SendSMSRequest, idempotencyKey string) (SMSMessage, error) {
	var out SMSMessage
	err := c.do(ctx, http.MethodPost, "/v1/sms/messages", req, idemExtra(idempotencyKey), &out)
	return out, err
}

func (c *Client) ListSMS(ctx context.Context, params url.Values) (SMSMessageList, error) {
	var out SMSMessageList
	err := c.do(ctx, http.MethodGet, "/v1/sms/messages"+query(params), nil, nil, &out)
	return out, err
}

type SMSInboundList struct {
	Data       []json.RawMessage `json:"data"`
	NextCursor *string           `json:"next_cursor"`
}

func (c *Client) ListSMSInbound(ctx context.Context, params url.Values) (SMSInboundList, error) {
	var out SMSInboundList
	err := c.do(ctx, http.MethodGet, "/v1/sms/inbound"+query(params), nil, nil, &out)
	return out, err
}

type SMSTemplate struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Version   int      `json:"version"`
	Body      string   `json:"body"`
	Variables []string `json:"variables"`
}

type SMSTemplateList struct {
	Data []SMSTemplate `json:"data"`
}

type SMSTemplateVersion struct {
	Version   int      `json:"version"`
	Body      string   `json:"body"`
	Variables []string `json:"variables"`
}

type SMSTemplateVersionList struct {
	Data []SMSTemplateVersion `json:"data"`
}

func (c *Client) ListSMSTemplates(ctx context.Context) (SMSTemplateList, error) {
	var out SMSTemplateList
	err := c.do(ctx, http.MethodGet, "/v1/sms/templates", nil, nil, &out)
	return out, err
}

func (c *Client) CreateSMSTemplate(ctx context.Context, name, body string) (SMSTemplate, error) {
	var out SMSTemplate
	err := c.do(ctx, http.MethodPost, "/v1/sms/templates", map[string]any{"name": name, "body": body}, nil, &out)
	return out, err
}

func (c *Client) UpdateSMSTemplate(ctx context.Context, id string, patch map[string]any) (SMSTemplate, error) {
	var out SMSTemplate
	err := c.do(ctx, http.MethodPatch, "/v1/sms/templates/"+url.PathEscape(id), patch, nil, &out)
	return out, err
}

func (c *Client) DeleteSMSTemplate(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/sms/templates/"+url.PathEscape(id), nil, nil, nil)
}

func (c *Client) ListSMSTemplateVersions(ctx context.Context, id string) (SMSTemplateVersionList, error) {
	var out SMSTemplateVersionList
	err := c.do(ctx, http.MethodGet, "/v1/sms/templates/"+url.PathEscape(id)+"/versions", nil, nil, &out)
	return out, err
}

func (c *Client) PreviewSMSTemplate(ctx context.Context, id string, variables map[string]string, version int) (map[string]any, error) {
	var out map[string]any
	body := map[string]any{"variables": variables}
	if version > 0 {
		body["version"] = version
	}
	err := c.do(ctx, http.MethodPost, "/v1/sms/templates/"+url.PathEscape(id)+"/preview", body, nil, &out)
	return out, err
}

func (c *Client) SendSMSBatch(ctx context.Context, messages []SendSMSRequest) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/v1/sms/batch", map[string]any{"messages": messages}, nil, &out)
	return out, err
}

func (c *Client) LookupSMSNumber(ctx context.Context, number, senderID string) (map[string]any, error) {
	var out map[string]any
	body := map[string]any{"number": number}
	if senderID != "" {
		body["sender_id"] = senderID
	}
	err := c.do(ctx, http.MethodPost, "/v1/sms/lookup", body, nil, &out)
	return out, err
}

type SMSBroadcastCounts struct {
	Total      int `json:"total"`
	Pending    int `json:"pending"`
	Queued     int `json:"queued"`
	Suppressed int `json:"suppressed"`
	Failed     int `json:"failed"`
	Canceled   int `json:"canceled"`
}

type SMSBroadcast struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Body        string             `json:"body"`
	Status      string             `json:"status"`
	SenderID    *string            `json:"sender_id"`
	ScheduledAt *string            `json:"scheduled_at"`
	Counts      SMSBroadcastCounts `json:"counts"`
	Recipients  []map[string]any   `json:"recipients,omitempty"`
}

type SMSBroadcastList struct {
	Data []SMSBroadcast `json:"data"`
}

type CreateSMSBroadcastRequest struct {
	Name            string            `json:"name"`
	Body            string            `json:"body,omitempty"`
	TemplateID      string            `json:"template_id,omitempty"`
	TemplateVersion *int              `json:"template_version,omitempty"`
	Variables       map[string]string `json:"variables,omitempty"`
	SenderID        string            `json:"sender_id,omitempty"`
	Recipients      []string          `json:"recipients"`
	ScheduledAt     string            `json:"scheduled_at,omitempty"`
}

func (c *Client) ListSMSBroadcasts(ctx context.Context) (SMSBroadcastList, error) {
	var out SMSBroadcastList
	err := c.do(ctx, http.MethodGet, "/v1/sms/broadcasts", nil, nil, &out)
	return out, err
}

func (c *Client) CreateSMSBroadcast(ctx context.Context, req CreateSMSBroadcastRequest) (SMSBroadcast, error) {
	var out SMSBroadcast
	err := c.do(ctx, http.MethodPost, "/v1/sms/broadcasts", req, nil, &out)
	return out, err
}

func (c *Client) GetSMSBroadcast(ctx context.Context, id string) (SMSBroadcast, error) {
	var out SMSBroadcast
	err := c.do(ctx, http.MethodGet, "/v1/sms/broadcasts/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) SendSMSBroadcast(ctx context.Context, id string) (SMSBroadcast, error) {
	var out SMSBroadcast
	err := c.do(ctx, http.MethodPost, "/v1/sms/broadcasts/"+url.PathEscape(id)+"/send", map[string]any{}, nil, &out)
	return out, err
}

func (c *Client) CancelSMSBroadcast(ctx context.Context, id string) (SMSBroadcast, error) {
	var out SMSBroadcast
	err := c.do(ctx, http.MethodPost, "/v1/sms/broadcasts/"+url.PathEscape(id)+"/cancel", map[string]any{}, nil, &out)
	return out, err
}

func (c *Client) DeleteSMSBroadcast(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/sms/broadcasts/"+url.PathEscape(id), nil, nil, nil)
}

type SendPushRequest struct {
	SubscriptionID string         `json:"subscription_id"`
	SenderID       string         `json:"sender_id,omitempty"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	URL            string         `json:"url,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

type PushMessage struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Status string `json:"status"`
}

type PushMessageList struct {
	Data       []PushMessage `json:"data"`
	NextCursor *string       `json:"next_cursor"`
}

func (c *Client) SendPush(ctx context.Context, req SendPushRequest, idempotencyKey string) (PushMessage, error) {
	var out PushMessage
	err := c.do(ctx, http.MethodPost, "/v1/push/messages", req, idemExtra(idempotencyKey), &out)
	return out, err
}

func (c *Client) ListPush(ctx context.Context, params url.Values) (PushMessageList, error) {
	var out PushMessageList
	err := c.do(ctx, http.MethodGet, "/v1/push/messages"+query(params), nil, nil, &out)
	return out, err
}

// --- Verifications (OTP) ---

type CreateVerificationRequest struct {
	Channel     string         `json:"channel"`
	To          string         `json:"to"`
	From        string         `json:"from,omitempty"`
	SenderID    string         `json:"sender_id,omitempty"`
	TemplateID  string         `json:"template_id,omitempty"`
	CodeLength  int            `json:"code_length,omitempty"`
	TTLSeconds  int            `json:"ttl_seconds,omitempty"`
	MaxAttempts int            `json:"max_attempts,omitempty"`
	Subject     string         `json:"subject,omitempty"`
	BrandName   string         `json:"brand_name,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

type Verification struct {
	ID          string         `json:"id"`
	Mode        string         `json:"mode"`
	Channel     string         `json:"channel"`
	To          string         `json:"to"`
	Status      string         `json:"status"`
	Attempts    int            `json:"attempts"`
	MaxAttempts int            `json:"max_attempts"`
	MessageID   *string        `json:"message_id"`
	Metadata    map[string]any `json:"metadata"`
	ExpiresAt   string         `json:"expires_at"`
	VerifiedAt  *string        `json:"verified_at"`
	CreatedAt   string         `json:"created_at"`
	TestCode    string         `json:"test_code,omitempty"`
}

type VerificationList struct {
	Data       []Verification `json:"data"`
	NextCursor *string        `json:"next_cursor"`
}

type CheckVerificationResult struct {
	ID                string  `json:"id"`
	Status            string  `json:"status"`
	Valid             bool    `json:"valid"`
	Attempts          int     `json:"attempts"`
	MaxAttempts       int     `json:"max_attempts"`
	RemainingAttempts int     `json:"remaining_attempts"`
	VerifiedAt        *string `json:"verified_at"`
}

func (c *Client) CreateVerification(ctx context.Context, req CreateVerificationRequest, idempotencyKey string) (Verification, error) {
	var out Verification
	err := c.do(ctx, http.MethodPost, "/v1/verifications", req, idemExtra(idempotencyKey), &out)
	return out, err
}

func (c *Client) ListVerifications(ctx context.Context, params url.Values) (VerificationList, error) {
	var out VerificationList
	err := c.do(ctx, http.MethodGet, "/v1/verifications"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) GetVerification(ctx context.Context, id string) (Verification, error) {
	var out Verification
	err := c.do(ctx, http.MethodGet, "/v1/verifications/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) CheckVerification(ctx context.Context, id, code string) (CheckVerificationResult, error) {
	var out CheckVerificationResult
	err := c.do(ctx, http.MethodPost, "/v1/verifications/"+url.PathEscape(id)+"/check", map[string]string{"code": code}, nil, &out)
	return out, err
}

func (c *Client) CancelVerification(ctx context.Context, id string) (Verification, error) {
	var out Verification
	err := c.do(ctx, http.MethodPost, "/v1/verifications/"+url.PathEscape(id)+"/cancel", nil, nil, &out)
	return out, err
}

// --- Voice calls ---

type VoiceSenderConfig struct {
	BaseURL   string `json:"base_url,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	AuthStyle string `json:"auth_style,omitempty"`
	AnswerURL string `json:"answer_url,omitempty"`
}

type VoiceSender struct {
	ID             string         `json:"id"`
	Kind           string         `json:"kind"`
	Name           string         `json:"name"`
	Enabled        bool           `json:"enabled"`
	FromNumber     string         `json:"from_number"`
	CredentialsSet bool           `json:"credentials_set"`
	Config         map[string]any `json:"config"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`
}

type VoiceSenderList struct {
	Data []VoiceSender `json:"data"`
}

type CreateVoiceSenderRequest struct {
	Kind        string             `json:"kind"`
	Name        string             `json:"name"`
	Enabled     *bool              `json:"enabled,omitempty"`
	FromNumber  string             `json:"from_number"`
	Credentials map[string]any     `json:"credentials,omitempty"`
	Config      *VoiceSenderConfig `json:"config,omitempty"`
}

type UpdateVoiceSenderRequest struct {
	Name        *string            `json:"name,omitempty"`
	Enabled     *bool              `json:"enabled,omitempty"`
	FromNumber  *string            `json:"from_number,omitempty"`
	Credentials map[string]any     `json:"credentials,omitempty"`
	Config      *VoiceSenderConfig `json:"config,omitempty"`
}

type VoiceCall struct {
	ID              string         `json:"id"`
	Mode            string         `json:"mode"`
	SenderID        *string        `json:"sender_id"`
	To              string         `json:"to"`
	From            string         `json:"from"`
	TTSText         *string        `json:"tts_text"`
	TTSVoice        *string        `json:"tts_voice"`
	TTSLanguage     *string        `json:"tts_language"`
	AudioURL        *string        `json:"audio_url"`
	Record          bool           `json:"record"`
	Status          string         `json:"status"`
	Attempts        int            `json:"attempts"`
	ScheduledAt     *string        `json:"scheduled_at"`
	ProviderCallID  *string        `json:"provider_call_id"`
	DurationSeconds *int           `json:"duration_seconds"`
	RecordingURL    *string        `json:"recording_url"`
	HasRecording    bool           `json:"has_recording"`
	LastError       *string        `json:"last_error"`
	StartedAt       *string        `json:"started_at"`
	AnsweredAt      *string        `json:"answered_at"`
	EndedAt         *string        `json:"ended_at"`
	Metadata        map[string]any `json:"metadata"`
	CreatedAt       string         `json:"created_at"`
	UpdatedAt       string         `json:"updated_at"`
}

type VoiceCallList struct {
	Data       []VoiceCall `json:"data"`
	NextCursor *string     `json:"next_cursor"`
}

type CreateVoiceCallRequest struct {
	To          string         `json:"to"`
	From        string         `json:"from,omitempty"`
	SenderID    string         `json:"sender_id,omitempty"`
	TTSText     string         `json:"tts_text,omitempty"`
	TTSVoice    string         `json:"tts_voice,omitempty"`
	TTSLanguage string         `json:"tts_language,omitempty"`
	AudioURL    string         `json:"audio_url,omitempty"`
	Record      bool           `json:"record,omitempty"`
	ScheduledAt *time.Time     `json:"scheduled_at,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

type VoiceInboundCall struct {
	ID              string         `json:"id"`
	SenderID        *string        `json:"sender_id"`
	FromNumber      string         `json:"from_number"`
	ToNumber        string         `json:"to_number"`
	ProviderCallID  *string        `json:"provider_call_id"`
	Status          string         `json:"status"`
	DurationSeconds *int           `json:"duration_seconds"`
	RecordingURL    *string        `json:"recording_url"`
	Digits          *string        `json:"digits"`
	RawPayload      map[string]any `json:"raw_payload"`
	CreatedAt       string         `json:"created_at"`
}

type VoiceInboundCallList struct {
	Data       []VoiceInboundCall `json:"data"`
	NextCursor *string            `json:"next_cursor"`
}

func (c *Client) ListVoiceSenders(ctx context.Context) (VoiceSenderList, error) {
	var out VoiceSenderList
	err := c.do(ctx, http.MethodGet, "/v1/voice/senders", nil, nil, &out)
	return out, err
}

func (c *Client) GetVoiceSender(ctx context.Context, id string) (VoiceSender, error) {
	var out VoiceSender
	err := c.do(ctx, http.MethodGet, "/v1/voice/senders/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) CreateVoiceSender(ctx context.Context, req CreateVoiceSenderRequest) (VoiceSender, error) {
	var out VoiceSender
	err := c.do(ctx, http.MethodPost, "/v1/voice/senders", req, nil, &out)
	return out, err
}

func (c *Client) UpdateVoiceSender(ctx context.Context, id string, req UpdateVoiceSenderRequest) (VoiceSender, error) {
	var out VoiceSender
	err := c.do(ctx, http.MethodPatch, "/v1/voice/senders/"+url.PathEscape(id), req, nil, &out)
	return out, err
}

func (c *Client) DeleteVoiceSender(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/voice/senders/"+url.PathEscape(id), nil, nil, nil)
}

func (c *Client) CreateVoiceCall(ctx context.Context, req CreateVoiceCallRequest, idempotencyKey string) (VoiceCall, error) {
	var out VoiceCall
	err := c.do(ctx, http.MethodPost, "/v1/voice/calls", req, idemExtra(idempotencyKey), &out)
	return out, err
}

func (c *Client) ListVoiceCalls(ctx context.Context, params url.Values) (VoiceCallList, error) {
	var out VoiceCallList
	err := c.do(ctx, http.MethodGet, "/v1/voice/calls"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) GetVoiceCall(ctx context.Context, id string) (VoiceCall, error) {
	var out VoiceCall
	err := c.do(ctx, http.MethodGet, "/v1/voice/calls/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *Client) CancelVoiceCall(ctx context.Context, id string) (VoiceCall, error) {
	var out VoiceCall
	err := c.do(ctx, http.MethodPost, "/v1/voice/calls/"+url.PathEscape(id)+"/cancel", nil, nil, &out)
	return out, err
}

// GetVoiceCallRecording fetches the proxied audio recording bytes
// (GET /v1/voice/calls/{id}/recording).
func (c *Client) GetVoiceCallRecording(ctx context.Context, id string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/voice/calls/"+url.PathEscape(id)+"/recording", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	if c.Project != "" {
		req.Header.Set("Herald-Project", c.Project)
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var wrap struct {
			Error Error `json:"error"`
		}
		_ = json.Unmarshal(data, &wrap)
		wrap.Error.Status = resp.StatusCode
		if wrap.Error.Code == "" {
			wrap.Error.Code = "unknown"
			wrap.Error.Message = strings.TrimSpace(string(data))
		}
		return nil, &wrap.Error
	}
	return data, nil
}

func (c *Client) ListVoiceInbound(ctx context.Context, params url.Values) (VoiceInboundCallList, error) {
	var out VoiceInboundCallList
	err := c.do(ctx, http.MethodGet, "/v1/voice/inbound"+query(params), nil, nil, &out)
	return out, err
}

func (c *Client) GetVoiceInbound(ctx context.Context, id string) (VoiceInboundCall, error) {
	var out VoiceInboundCall
	err := c.do(ctx, http.MethodGet, "/v1/voice/inbound/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

// --- Security & Instance Settings & Conversations ---

type SecuritySettings struct {
	RequireTOTP                 bool `json:"require_totp"`
	EncryptBodiesAtRest         bool `json:"encrypt_bodies_at_rest"`
	InstanceEncryptBodiesAtRest bool `json:"instance_encrypt_bodies_at_rest"`
	SIEMEnabled                 bool `json:"siem_enabled"`
	SIEMWebhookSet              bool `json:"siem_webhook_set"`
}

type UpdateSecuritySettingsRequest struct {
	RequireTOTP         *bool   `json:"require_totp,omitempty"`
	EncryptBodiesAtRest *bool   `json:"encrypt_bodies_at_rest,omitempty"`
	SIEMEnabled         *bool   `json:"siem_enabled,omitempty"`
	SIEMWebhookURL      *string `json:"siem_webhook_url,omitempty"`
}

func (c *Client) GetSecuritySettings(ctx context.Context) (SecuritySettings, error) {
	var out SecuritySettings
	err := c.do(ctx, http.MethodGet, "/v1/settings/security", nil, nil, &out)
	return out, err
}

func (c *Client) UpdateSecuritySettings(ctx context.Context, req UpdateSecuritySettingsRequest) (SecuritySettings, error) {
	var out SecuritySettings
	err := c.do(ctx, http.MethodPatch, "/v1/settings/security", req, nil, &out)
	return out, err
}

func (c *Client) ListInstanceSettings(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/v1/settings/instance", nil, nil, &out)
	return out, err
}

func (c *Client) UpdateInstanceSetting(ctx context.Context, key, value string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPatch, "/v1/settings/instance", map[string]any{"values": map[string]string{key: value}}, nil, &out)
	return out, err
}

type MarkSMSConversationReadResponse struct {
	PeerNumber  string `json:"peer_number"`
	UnreadCount int    `json:"unread_count"`
	Updated     int64  `json:"updated"`
}

func (c *Client) MarkSMSConversationRead(ctx context.Context, number string) (MarkSMSConversationReadResponse, error) {
	var out MarkSMSConversationReadResponse
	err := c.do(ctx, http.MethodPost, "/v1/sms/conversations/"+url.PathEscape(number)+"/read", map[string]any{}, nil, &out)
	return out, err
}

// BatchSendResponse is POST /v1/emails/batch's result envelope.
type BatchSendResponse struct {
	Data []BatchEmailResult `json:"data"`
}

type BatchEmailResult struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	MessageID string `json:"message_id,omitempty"`
	Error     *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}
