package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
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
	Name     string  `json:"name"`
	Provider *string `json:"provider"`
	Region   *string `json:"region"`
}

var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// dkimSelector is the stored selector only when herald holds the signing
// key; SES-managed domains store the same default but sign in AWS.
func dkimSelector(d store.Domain) *string {
	if d.Provider != nil && strings.EqualFold(strings.TrimSpace(*d.Provider), "ses") {
		return nil
	}
	if strings.TrimSpace(d.DKIMSelector) == "" {
		return nil
	}
	return &d.DKIMSelector
}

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
		"provider": d.Provider, "region": d.Region, "records_required": requiredRecordCount(dnsRecords(d, h.outboundProvider)), "records_found": found,
		"dkim_selector": dkimSelector(d), "dkim_public_key": d.DKIMPublicKey,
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
	providerName := h.outboundProvider
	if providerName == "" {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The instance outbound provider is not configured.")
		return
	}
	if req.Provider != nil {
		requested := strings.ToLower(strings.TrimSpace(*req.Provider))
		if requested != "ses" && requested != "smtp" {
			fail(c, http.StatusBadRequest, "invalid_provider", "provider must be ses or smtp.")
			return
		}
		if requested != providerName {
			fail(c, http.StatusUnprocessableEntity, "provider_mismatch", "This instance sends through "+providerName+"; per-domain providers arrive in v0.2.")
			return
		}
		providerName = requested
	}
	region := req.Region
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
	d, err := h.store.CreateDomain(c.Request.Context(), keyOf(c).ProjectID, req.Name, &providerName, region, sealed, publicKey)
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

type updateDomainRequest struct {
	Sending   *bool `json:"sending"`
	Receiving *bool `json:"receiving"`
}

// patchDomain is the ui.md section 7 domain-edit row: the sending and
// receiving switches only. A domain doing neither is refused.
func (h *handlers) patchDomain(c *gin.Context) {
	var req updateDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil || (req.Sending == nil && req.Receiving == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "Body must set at least one of sending or receiving.")
		return
	}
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
	if req.Sending != nil {
		d.Sending = *req.Sending
	}
	if req.Receiving != nil {
		d.Receiving = *req.Receiving
	}
	if !d.Sending && !d.Receiving {
		fail(c, http.StatusBadRequest, "invalid_domain_switches", "A domain must send, receive, or both.")
		return
	}
	updated, err := h.store.UpdateDomainSwitches(c.Request.Context(), projectID, domainID, d.Sending, d.Receiving)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.domainJSON(updated, h.domainFoundCount(updated)))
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
	v1.GET("/domains", need(apikey.Read), h.listDomains)
	v1.PATCH("/domains/:id", need(apikey.Admin), h.patchDomain)
	v1.DELETE("/domains/:id", need(apikey.Admin), h.deleteDomain)
	v1.GET("/domains/:id/records", need(apikey.Read), h.domainRecords)
	v1.POST("/domains/:id/verify", need(apikey.Admin), h.verifyDomain)
}
