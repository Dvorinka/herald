package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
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

func domainJSON(d store.Domain, found int) gin.H {
	return gin.H{"id": d.ID, "name": d.Name, "status": d.Status, "sending": d.Sending, "receiving": d.Receiving,
		"provider": d.Provider, "region": d.Region, "records_required": 3, "records_found": found,
		"checked_at": d.CheckedAt, "created_at": d.CreatedAt}
}

func domainFoundCount(d store.Domain) int {
	if d.Status == "verified" {
		return 3
	}
	return 0
}

func dnsRecords(d store.Domain) []gin.H {
	spf := "v=spf1 mx ~all"
	if d.Provider != nil && *d.Provider == "ses" {
		spf = "v=spf1 include:amazonses.com ~all"
	}
	return []gin.H{
		{"purpose": "SPF sender policy", "type": "TXT", "host": d.Name, "value": spf, "required": true},
		{"purpose": "DKIM key 1", "type": "TXT", "host": d.DKIMSelector + "._domainkey." + d.Name,
			"value": "v=DKIM1; k=rsa; p=" + d.DKIMPublicKey, "required": true},
		{"purpose": "DMARC policy", "type": "TXT", "host": "_dmarc." + d.Name,
			"value": "v=DMARC1; p=quarantine; rua=mailto:postmaster@" + d.Name, "required": true},
	}
}

func lookupTXTs(ctx context.Context, host string) ([]string, error) {
	values, err := net.DefaultResolver.LookupTXT(ctx, host)
	if err != nil {
		return nil, err
	}
	return values, nil
}

func checkRecords(ctx context.Context, d store.Domain) ([]gin.H, int) {
	records := dnsRecords(d)
	foundCount := 0
	for i, r := range records {
		values, err := lookupTXTs(ctx, r["host"].(string))
		state := "missing"
		var found any
		if err == nil {
			for _, value := range values {
				if value == r["value"].(string) {
					state = "found"
					foundCount++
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
	sealed, publicKey, err := generateDKIM(h.secretKey)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Domain keys cannot be generated with this configuration.")
		return
	}
	d, err := h.store.CreateDomain(c.Request.Context(), keyOf(c).ProjectID, req.Name, req.Provider, req.Region, sealed, publicKey)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "domain_exists", "That domain is already registered in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the domain. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, domainJSON(d, 0))
}

func (h *handlers) listDomains(c *gin.Context) {
	ds, err := h.store.ListDomains(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list domains. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, d := range ds {
		data = append(data, domainJSON(d, domainFoundCount(d)))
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
	records, found := checkRecords(c.Request.Context(), d)
	c.JSON(http.StatusOK, gin.H{"domain": domainJSON(d, found), "records": records})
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
	records, found := checkRecords(c.Request.Context(), d)
	status := "failing"
	if found == len(records) {
		status = "verified"
	}
	if err := h.store.MarkDomainChecked(c.Request.Context(), domainID, status); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the DNS check. Try again shortly.")
		return
	}
	d.Status = status
	now := time.Now()
	d.CheckedAt = &now
	c.JSON(http.StatusOK, gin.H{"domain": domainJSON(d, found), "records": records})
}

func (h *handlers) registerDomainRoutes(v1 *gin.RouterGroup) {
	v1.POST("/domains", need(apikey.Admin), h.createDomain)
	v1.GET("/domains", need(apikey.Read), h.listDomains)
	v1.GET("/domains/:id/records", need(apikey.Read), h.domainRecords)
	v1.POST("/domains/:id/verify", need(apikey.Admin), h.verifyDomain)
}
