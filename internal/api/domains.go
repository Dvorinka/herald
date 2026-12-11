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
// provider_id distinguishes omitted (400), null (clear) and a value.
type updateDomainRequest struct {
	Clear      bool
	ProviderID string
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

// insertDomain is the shared create path: DKIM material for non-SES
// providers, then the store insert. name must already be normalized and
// validated by the caller's own rules; providerName is the resolved provider
// and providerID its selected provider row, if any (nil for instance sends).
func (h *handlers) insertDomain(ctx context.Context, projectID, name, providerName string, providerID *string, region *string) (store.Domain, *requestError) {
	if providerName == "" {
		return store.Domain{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "The instance outbound provider is not configured."}
	}
	var sealed []byte
	var publicKey *string
	if providerName != "ses" {
		generated, public, err := generateDKIM(h.secretKey)
		if err != nil {
			return store.Domain{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Domain keys cannot be generated with this configuration."}
		}
		sealed = generated
		publicKey = &public
	}
	d, err := h.store.CreateDomain(ctx, projectID, name, &providerName, providerID, region, sealed, publicKey)
	if errors.Is(err, store.ErrExists) {
		return store.Domain{}, &requestError{status: http.StatusConflict, code: "domain_exists", msg: "That domain is already registered in this project."}
	}
	if err != nil {
		return store.Domain{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not create the domain. Try again shortly."}
	}
	return d, nil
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

	var selectedID *string
	if selected != nil {
		selectedID = &selected.ID
	}
	d, rerr := h.insertDomain(c.Request.Context(), projectID, req.Name, providerName, selectedID, region)
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusCreated, h.domainJSON(d, 0))
}

// decodeUpdateDomain reads provider_id as a raw field so omitted (400),
// explicit null (clear) and a string value stay distinct.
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
	field, present := probe["provider_id"]
	if !present {
		fail(c, http.StatusBadRequest, "invalid_request", "provider_id is required (null clears the selection).")
		return updateDomainRequest{}, false
	}
	if string(field) == "null" {
		return updateDomainRequest{Clear: true}, true
	}
	var id string
	if err := json.Unmarshal(field, &id); err != nil || strings.TrimSpace(id) == "" {
		fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id must be a provider id or null.")
		return updateDomainRequest{}, false
	}
	return updateDomainRequest{ProviderID: strings.TrimSpace(id)}, true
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
	updated, err := h.store.SetDomainProvider(ctx, projectID, domainID, providerID, providerType, region, sealed, publicKey)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.domainJSON(updated, 0))
}

// decodeUpdateDomain reads provider_id as a raw field so omitted (400),
// explicit null (clear) and a string value stay distinct.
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
	field, present := probe["provider_id"]
	if !present {
		fail(c, http.StatusBadRequest, "invalid_request", "provider_id is required (null clears the selection).")
		return updateDomainRequest{}, false
	}
	if string(field) == "null" {
		return updateDomainRequest{Clear: true}, true
	}
	var id string
	if err := json.Unmarshal(field, &id); err != nil || strings.TrimSpace(id) == "" {
		fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id must be a provider id or null.")
		return updateDomainRequest{}, false
	}
	return updateDomainRequest{ProviderID: strings.TrimSpace(id)}, true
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
	updated, err := h.store.SetDomainProvider(ctx, projectID, domainID, providerID, providerType, region, sealed, publicKey)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
		return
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

// domainWithRecords reads the domain and runs the live DNS check without
// recording it — the read path behind GET /v1/domains/:id/records and
// GET /resend/domains/:id.
func (h *handlers) domainWithRecords(ctx context.Context, projectID, domainID string) (store.Domain, []gin.H, int, *requestError) {
	d, err := h.store.GetDomain(ctx, projectID, domainID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Domain{}, nil, 0, &requestError{status: http.StatusNotFound, code: "not_found", msg: "There is no domain with that id in this project."}
	}
	if err != nil {
		return store.Domain{}, nil, 0, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the domain. Try again shortly."}
	}
	records, found := checkRecords(ctx, d, h.outboundProvider, h.lookupTXT)
	return d, records, found, nil
}

// checkAndMarkDomain is the verify path: live DNS check, then the status is
// persisted with its domain.* event.
func (h *handlers) checkAndMarkDomain(ctx context.Context, projectID, domainID string) (store.Domain, []gin.H, int, *requestError) {
	d, records, found, rerr := h.domainWithRecords(ctx, projectID, domainID)
	if rerr != nil {
		return store.Domain{}, nil, 0, rerr
	}
	status := "failing"
	if found == requiredRecordCount(records) {
		status = "verified"
	}
	if err := h.store.MarkDomainChecked(ctx, domainID, status); err != nil {
		return store.Domain{}, nil, 0, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not save the DNS check. Try again shortly."}
	}
	d.Status = status
	now := time.Now()
	d.CheckedAt = &now
	return d, records, found, nil
}

func (h *handlers) domainRecords(c *gin.Context) {
	d, records, found, rerr := h.domainWithRecords(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusOK, gin.H{"domain": h.domainJSON(d, found), "records": records, "instructions": domainInstructions(d, h.outboundProvider)})
}

func (h *handlers) verifyDomain(c *gin.Context) {
	d, records, found, rerr := h.checkAndMarkDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusOK, gin.H{"domain": h.domainJSON(d, found), "records": records, "instructions": domainInstructions(d, h.outboundProvider)})
}

func (h *handlers) deleteDomain(c *gin.Context) {
	err := h.store.DeleteDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrInUse) {
		fail(c, http.StatusConflict, "domain_in_use", "Mail from this domain is still scheduled, queued or sending. Wait for it to finish or cancel it, then delete the domain.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the domain. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerDomainRoutes(v1 *gin.RouterGroup) {
	v1.POST("/domains", need(apikey.Admin), h.createDomain)
	v1.PATCH("/domains/:id", need(apikey.Admin), h.updateDomain)
	v1.GET("/domains", need(apikey.Read), h.listDomains)
	v1.DELETE("/domains/:id", need(apikey.Admin), h.deleteDomain)
	v1.GET("/domains/:id/records", need(apikey.Read), h.domainRecords)
	v1.POST("/domains/:id/verify", need(apikey.Admin), h.verifyDomain)
}
