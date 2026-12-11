package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type createDomainRequest struct {
	Name       string  `json:"name"`
	Provider   *string `json:"provider"`
	ProviderID *string `json:"provider_id"`
	Region     *string `json:"region"`
}

// updateDomainRequest is decoded from a raw field probe (see updateDomain):
// provider_id distinguishes omitted (keep), null (clear) and a value;
// Sending/Receiving are nil when omitted (keep).
type updateDomainRequest struct {
	HasProvider bool
	Clear       bool
	ProviderID  string
	Sending     *bool
	Receiving   *bool
}

var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

func domainProvider(d store.Domain, instanceProvider string) string {
	if d.Provider != nil {
		if provider := strings.ToLower(strings.TrimSpace(*d.Provider)); provider != "" {
			return provider
		}
	}
	return instanceProvider
}

func requiredRecordCount(records []gin.H) int {
	count := 0
	for _, r := range records {
		if required, _ := r["required"].(bool); required {
			count++
		}
	}
	return count
}

func (h *handlers) domainJSON(d store.Domain, found int) gin.H {
	return gin.H{"id": d.ID, "name": d.Name, "status": d.Status, "sending": d.Sending, "receiving": d.Receiving,
		"provider": d.Provider, "provider_id": d.ProviderID, "region": d.Region, "records_required": requiredRecordCount(dnsRecords(d, h.outboundProvider)), "records_found": found,
		"checked_at": d.CheckedAt, "created_at": d.CreatedAt}
}

func (h *handlers) domainFoundCount(d store.Domain) int {
	if d.Status == "verified" {
		return requiredRecordCount(dnsRecords(d, h.outboundProvider))
	}
	return 0
}

func dnsRecords(d store.Domain, instanceProvider string) []gin.H {
	spf := "v=spf1 mx ~all"
	if domainProvider(d, instanceProvider) == "ses" {
		spf = "v=spf1 include:amazonses.com ~all"
	}
	records := []gin.H{
		{"purpose": "SPF sender policy", "type": "TXT", "host": d.Name, "value": spf, "required": true},
	}
	if domainProvider(d, instanceProvider) != "ses" && d.DKIMPublicKey != nil && *d.DKIMPublicKey != "" {
		records = append(records, gin.H{"purpose": "DKIM key 1", "type": "TXT", "host": d.DKIMSelector + "._domainkey." + d.Name,
			"value": "v=DKIM1; k=rsa; p=" + *d.DKIMPublicKey, "required": true})
	}
	return append(records, gin.H{"purpose": "DMARC policy", "type": "TXT", "host": "_dmarc." + d.Name,
		"value": "v=DMARC1; p=quarantine; rua=mailto:postmaster@" + d.Name, "required": false})
}

func domainInstructions(d store.Domain, instanceProvider string) []string {
	if domainProvider(d, instanceProvider) != "ses" {
		return []string{}
	}
	region := ""
	if d.Region != nil && *d.Region != "" {
		region = " in the " + *d.Region + " region"
	}
	return []string{
		fmt.Sprintf("Create or open the %s domain identity in Amazon SES%s with Easy DKIM, then publish the three CNAME records SES shows. herald cannot know their tokens or hosted zone because it uses the SES SMTP interface and does not call the AWS control plane.", d.Name, region),
		"SES verifies the domain when it detects those CNAME records and signs accepted mail itself; herald does not add a DKIM signature for SES.",
	}
}

func lookupTXTs(ctx context.Context, host string) ([]string, error) {
	values, err := net.DefaultResolver.LookupTXT(ctx, host)
	if err != nil {
		return nil, err
	}
	return values, nil
}

func checkRecords(ctx context.Context, d store.Domain, instanceProvider string, lookupTXT func(context.Context, string) ([]string, error)) ([]gin.H, int) {
	records := dnsRecords(d, instanceProvider)
	foundCount := 0
	for i, r := range records {
		values, err := lookupTXT(ctx, r["host"].(string))
		state := "missing"
		var found any
		if err == nil {
			for _, value := range values {
				if value == r["value"].(string) {
					state = "found"
					if required, _ := r["required"].(bool); required {
						foundCount++
					}
					break
				}
				if strings.HasPrefix(value, strings.SplitN(r["value"].(string), ";", 2)[0]) || strings.HasPrefix(value, "v=spf1") {
					state = "mismatch"
					found = value
				}
			}
		}
		r["state"] = state
		r["found"] = found
		records[i] = r
	}
	return records, foundCount
}

func generateDKIM(key secret.Key) ([]byte, string, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", err
	}
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, "", err
	}
	sealed, err := secret.Seal(key, privPEM)
	if err != nil {
		return nil, "", err
	}
	return sealed, base64.StdEncoding.EncodeToString(pubDER), nil
}

func (h *handlers) createDomain(c *gin.Context) {
	var req createDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return
	}
	req.Name = strings.ToLower(strings.TrimSpace(req.Name))
	if !domainName.MatchString(req.Name) {
		fail(c, http.StatusBadRequest, "invalid_domain", "name must be a lowercase DNS domain such as example.com.")
		return
	}
	projectID := keyOf(c).ProjectID
	var selected *store.Provider
	if req.ProviderID != nil && strings.TrimSpace(*req.ProviderID) != "" {
		p, err := h.store.GetProvider(c.Request.Context(), projectID, strings.TrimSpace(*req.ProviderID))
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id does not name a provider in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
			return
		}
		selected = &p
	}
	providerName := h.outboundProvider
	if selected != nil {
		providerName = selected.Type
	}
	if req.Provider != nil {
		requested := strings.ToLower(strings.TrimSpace(*req.Provider))
		if requested != "ses" && requested != "smtp" {
			fail(c, http.StatusBadRequest, "invalid_provider", "provider must be ses or smtp.")
			return
		}
		if selected != nil {
			if requested != selected.Type {
				fail(c, http.StatusUnprocessableEntity, "provider_mismatch", "provider does not match the selected provider's type "+selected.Type+".")
				return
			}
		} else if providerName == "" {
			fail(c, http.StatusServiceUnavailable, "unavailable", "The instance outbound provider is not configured.")
			return
		} else if requested != providerName {
			fail(c, http.StatusUnprocessableEntity, "provider_mismatch", "This instance sends through "+providerName+"; select a provider row with provider_id to send through "+requested+".")
			return
		}
		providerName = requested
	}
	if providerName == "" {
		fail(c, http.StatusServiceUnavailable, "unavailable", "No outbound provider is configured for this domain.")
		return
	}
	region := req.Region
	if region == nil && selected != nil {
		region = selected.Region
	}
	if region != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*region))
		if trimmed == "" || len(trimmed) > 64 {
			fail(c, http.StatusBadRequest, "invalid_region", "region must be a non-empty value of at most 64 characters.")
			return
		}
		region = &trimmed
	}

	var sealed []byte
	var publicKey *string
	if providerName != "ses" {
		generated, public, err := generateDKIM(h.secretKey)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Domain keys cannot be generated with this configuration.")
			return
		}
		sealed = generated
		publicKey = &public
	}
	var selectedID *string
	if selected != nil {
		selectedID = &selected.ID
	}
	d, err := h.store.CreateDomain(c.Request.Context(), projectID, req.Name, &providerName, selectedID, region, sealed, publicKey)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "domain_exists", "That domain is already registered in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the domain. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, h.domainJSON(d, 0))
}

// decodeUpdateDomain reads fields raw so omitted (keep), explicit null
// (clear, provider_id only) and a value stay distinct. At least one of
// provider_id, sending or receiving must be present.
func decodeUpdateDomain(c *gin.Context) (updateDomainRequest, bool) {
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return updateDomainRequest{}, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return updateDomainRequest{}, false
	}
	var req updateDomainRequest
	if field, present := probe["provider_id"]; present {
		req.HasProvider = true
		if string(field) == "null" {
			req.Clear = true
		} else {
			var id string
			if err := json.Unmarshal(field, &id); err != nil || strings.TrimSpace(id) == "" {
				fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id must be a provider id or null.")
				return updateDomainRequest{}, false
			}
			req.ProviderID = strings.TrimSpace(id)
		}
	}
	for _, tc := range []struct {
		name string
		set  func(*bool)
	}{
		{"sending", func(b *bool) { req.Sending = b }},
		{"receiving", func(b *bool) { req.Receiving = b }},
	} {
		field, present := probe[tc.name]
		if !present {
			continue
		}
		var v bool
		if err := json.Unmarshal(field, &v); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", tc.name+" must be a boolean.")
			return updateDomainRequest{}, false
		}
		tc.set(&v)
	}
	if !req.HasProvider && req.Sending == nil && req.Receiving == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Send at least one of provider_id, sending or receiving.")
		return updateDomainRequest{}, false
	}
	return req, true
}

func (h *handlers) updateDomain(c *gin.Context) {
	req, ok := decodeUpdateDomain(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	projectID, domainID := keyOf(c).ProjectID, c.Param("id")
	d, err := h.store.GetDomain(ctx, projectID, domainID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	updated := d
	if req.HasProvider {
		var providerID, providerType, region *string
		region = d.Region
		if !req.Clear {
			p, err := h.store.GetProvider(ctx, projectID, req.ProviderID)
			if errors.Is(err, store.ErrNotFound) {
				fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id does not name a provider in this project.")
				return
			}
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
				return
			}
			providerID = &p.ID
			providerType = &p.Type
			if p.Type == "ses" {
				region = p.Region
			}
		} else if h.outboundProvider != "" {
			// Clearing the selection falls back to the instance provider.
			providerType = &h.outboundProvider
		}
		var sealed []byte
		var publicKey *string
		if (providerType == nil || *providerType != "ses") && d.DKIMPrivateEncrypted == nil {
			generated, public, err := generateDKIM(h.secretKey)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Domain keys cannot be generated with this configuration.")
				return
			}
			sealed = generated
			publicKey = &public
		}
		updated, err = h.store.SetDomainProvider(ctx, projectID, domainID, providerID, providerType, region, sealed, publicKey)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
			return
		}
	}
	if req.Sending != nil || req.Receiving != nil {
		sending, receiving := updated.Sending, updated.Receiving
		if req.Sending != nil {
			sending = *req.Sending
		}
		if req.Receiving != nil {
			receiving = *req.Receiving
		}
		updated, err = h.store.UpdateDomainFlags(ctx, projectID, domainID, sending, receiving)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
			return
		}
	}
	c.JSON(http.StatusOK, h.domainJSON(updated, 0))
}

func (h *handlers) listDomains(c *gin.Context) {
	ds, err := h.store.ListDomains(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list domains. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, d := range ds {
		data = append(data, h.domainJSON(d, h.domainFoundCount(d)))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) domainRecords(c *gin.Context) {
	d, err := h.store.GetDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	records, found := checkRecords(c.Request.Context(), d, h.outboundProvider, h.lookupTXT)
	c.JSON(http.StatusOK, gin.H{"domain": h.domainJSON(d, found), "records": records, "instructions": domainInstructions(d, h.outboundProvider)})
}

func (h *handlers) verifyDomain(c *gin.Context) {
	projectID, domainID := keyOf(c).ProjectID, c.Param("id")
	d, err := h.store.GetDomain(c.Request.Context(), projectID, domainID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	records, found := checkRecords(c.Request.Context(), d, h.outboundProvider, h.lookupTXT)
	status := "failing"
	if found == requiredRecordCount(records) {
		status = "verified"
	}
	if err := h.store.MarkDomainChecked(c.Request.Context(), domainID, status); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the DNS check. Try again shortly.")
		return
	}
	d.Status = status
	now := time.Now()
	d.CheckedAt = &now
	c.JSON(http.StatusOK, gin.H{"domain": h.domainJSON(d, found), "records": records, "instructions": domainInstructions(d, h.outboundProvider)})
}

func (h *handlers) registerDomainRoutes(v1 *gin.RouterGroup) {
	v1.POST("/domains", need(apikey.Admin), h.createDomain)
	v1.PATCH("/domains/:id", need(apikey.Admin), h.updateDomain)
	v1.GET("/domains", need(apikey.Read), h.listDomains)
	v1.GET("/domains/:id/records", need(apikey.Read), h.domainRecords)
	v1.POST("/domains/:id/verify", need(apikey.Admin), h.verifyDomain)
}
