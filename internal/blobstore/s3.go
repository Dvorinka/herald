package blobstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Config selects an S3-compatible endpoint. Endpoint set means path-style
// addressing against that endpoint (MinIO, R2, custom gateways); empty means
// AWS S3 virtual-hosted style derived from Region.
// ErrTooLarge reports that a fetched object exceeded Config.MaxReadBytes.
var ErrTooLarge = errors.New("blobstore: object exceeds maximum size")

type Config struct {
	Endpoint     string // e.g. https://<account>.r2.cloudflarestorage.com or http://127.0.0.1:9000
	Region       string // default us-east-1
	Bucket       string
	AccessKey    string
	SecretKey    string
	Prefix       string // optional key prefix, trailing slash normalized
	HTTP         *http.Client
	MaxReadBytes int64 // response body cap in bytes; 0 uses the 64 MiB default
}

type s3Store struct {
	cfg    Config
	client *http.Client
	now    func() time.Time
}

const defaultMaxReadBytes int64 = 64 << 20

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func validObjectKey(key string) bool {
	if key == "" || len(key) > 1024 || strings.HasPrefix(key, "/") {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] == 0x7f || key[i] == '\\' {
			return false
		}
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// ValidBucketName checks the DNS component before constructing a signed S3 request.
func ValidBucketName(name string) bool {
	return bucketName.MatchString(name) && !strings.Contains(name, "..") && net.ParseIP(name) == nil
}

// NewS3 validates cfg and returns a Store. No network call is made.
func NewS3(cfg Config) (Store, error) {
	if cfg.Bucket == "" || (cfg.Endpoint == "" && !ValidBucketName(cfg.Bucket)) {
		return nil, fmt.Errorf("blobstore: invalid bucket name")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("blobstore: access key and secret key are required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	if cfg.Prefix != "" && !strings.HasSuffix(cfg.Prefix, "/") {
		cfg.Prefix += "/"
	}
	if cfg.MaxReadBytes <= 0 {
		cfg.MaxReadBytes = defaultMaxReadBytes
	}
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &s3Store{cfg: cfg, client: client, now: time.Now}, nil
}

func (s *s3Store) objectURL(key string) (string, string, error) {
	if !validObjectKey(key) {
		return "", "", fmt.Errorf("blobstore: invalid object key")
	}
	full := s.cfg.Prefix + key
	escaped := escapeKey(full)
	if s.cfg.Endpoint != "" {
		return s.cfg.Endpoint + "/" + s.cfg.Bucket + "/" + escaped, "/" + s.cfg.Bucket + "/" + escaped, nil
	}
	host := s.cfg.Bucket + ".s3." + s.cfg.Region + ".amazonaws.com"
	return "https://" + host + "/" + escaped, "/" + escaped, nil
}

func escapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func (s *s3Store) do(ctx context.Context, method, key string, body []byte) ([]byte, error) {
	data, _, err := s.doHeaders(ctx, method, key, body)
	return data, err
}

func (s *s3Store) doHeaders(ctx context.Context, method, key string, body []byte) ([]byte, http.Header, error) {
	rawURL, canonicalURI, err := s.objectURL(key)
	if err != nil {
		return nil, nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, nil, err
	}
	now := s.now().UTC()
	payloadHash := sha256.Sum256(body)
	payloadHex := hex.EncodeToString(payloadHash[:])
	req.Header.Set("x-amz-content-sha256", payloadHex)
	req.Header.Set("x-amz-date", now.Format("20060102T150405Z"))
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = int64(len(body))
	}
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := "host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHex + "\n" +
		"x-amz-date:" + req.Header.Get("x-amz-date") + "\n"
	canonicalRequest := strings.Join([]string{
		method, canonicalURI, "", canonicalHeaders, signedHeaders, payloadHex,
	}, "\n")
	scope := now.Format("20060102") + "/" + s.cfg.Region + "/s3/aws4_request"
	canonicalHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "AWS4-HMAC-SHA256\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(canonicalHash[:])
	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), now.Format("20060102"))
	kRegion := hmacSHA256(kDate, s.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.cfg.AccessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("blobstore %s %s: %w", strings.ToLower(method), key, err)
	}
	defer resp.Body.Close()
	limit := s.cfg.MaxReadBytes
	if limit <= 0 {
		limit = defaultMaxReadBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && int64(len(data)) > limit {
		return nil, nil, ErrTooLarge
	}
	if resp.StatusCode == http.StatusNotFound && (method == http.MethodGet || method == http.MethodHead) {
		return nil, nil, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("blobstore %s %s: status %d: %s", strings.ToLower(method), key, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, resp.Header, nil
}

func (s *s3Store) Put(ctx context.Context, key string, data []byte) error {
	_, err := s.do(ctx, http.MethodPut, key, data)
	return err
}

func (s *s3Store) Get(ctx context.Context, key string) ([]byte, error) {
	return s.do(ctx, http.MethodGet, key, nil)
}

// Check probes the configured bucket with a signed HEAD request. It verifies
// credentials, region and bucket access without reading or storing an object.
func (s *s3Store) Check(ctx context.Context) error {
	rawURL, canonicalURI := s.bucketURL()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	emptyHash := sha256.Sum256(nil)
	payloadHex := hex.EncodeToString(emptyHash[:])
	req.Header.Set("x-amz-content-sha256", payloadHex)
	req.Header.Set("x-amz-date", now.Format("20060102T150405Z"))
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := "host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHex + "\n" +
		"x-amz-date:" + req.Header.Get("x-amz-date") + "\n"
	canonicalRequest := strings.Join([]string{
		http.MethodHead, canonicalURI, "", canonicalHeaders, signedHeaders, payloadHex,
	}, "\n")
	scope := now.Format("20060102") + "/" + s.cfg.Region + "/s3/aws4_request"
	canonicalHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "AWS4-HMAC-SHA256\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(canonicalHash[:])
	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), now.Format("20060102"))
	kRegion := hmacSHA256(kDate, s.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.cfg.AccessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("blobstore check bucket: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("blobstore check bucket: status %d", resp.StatusCode)
	}
	return nil
}

// CheckBucket builds an S3 client from cfg and probes the bucket.
func CheckBucket(ctx context.Context, cfg Config) error {
	st, err := NewS3(cfg)
	if err != nil {
		return err
	}
	s, ok := st.(*s3Store)
	if !ok {
		return fmt.Errorf("blobstore check bucket: unsupported store")
	}
	return s.Check(ctx)
}

// Head reports the stored size of key without downloading its body. It is
// the existence probe `herald backup verify` uses for sampled objects; it
// is deliberately not part of the Store interface.
func (s *s3Store) Head(ctx context.Context, key string) (int64, error) {
	_, header, err := s.doHeaders(ctx, http.MethodHead, key, nil)
	if err != nil {
		return 0, err
	}
	size, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("blobstore head %s: bad Content-Length %q", key, header.Get("Content-Length"))
	}
	return size, nil
}

func (s *s3Store) Delete(ctx context.Context, key string) error {
	_, err := s.do(ctx, http.MethodDelete, key, nil)
	return err
}

type listPage struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool     `xml:"IsTruncated"`
	NextContinuationToken string   `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string    `xml:"Key"`
		LastModified time.Time `xml:"LastModified"`
		Size         int64     `xml:"Size"`
	} `xml:"Contents"`
}

// List pages through ListObjectsV2 under prefix. Signing mirrors do, with
// the canonical query string sorted by parameter name as SigV4 requires.
func (s *s3Store) List(ctx context.Context, prefix string) ([]Object, error) {
	fullPrefix := s.cfg.Prefix + prefix
	var out []Object
	token := ""
	const maxListPages = 10000
	for pageNum := 0; ; pageNum++ {
		if pageNum >= maxListPages {
			return nil, fmt.Errorf("blobstore list: exceeded %d pages", maxListPages)
		}
		query := url.Values{"list-type": {"2"}, "prefix": {fullPrefix}}
		if token != "" {
			query.Set("continuation-token", token)
		}
		rawURL, canonicalURI := s.bucketURL()
		rawURL += "?" + query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		now := s.now().UTC()
		emptyHash := sha256.Sum256(nil)
		payloadHex := hex.EncodeToString(emptyHash[:])
		req.Header.Set("x-amz-content-sha256", payloadHex)
		req.Header.Set("x-amz-date", now.Format("20060102T150405Z"))
		signedHeaders := "host;x-amz-content-sha256;x-amz-date"
		canonicalHeaders := "host:" + req.URL.Host + "\n" +
			"x-amz-content-sha256:" + payloadHex + "\n" +
			"x-amz-date:" + req.Header.Get("x-amz-date") + "\n"
		names := []string{"continuation-token", "list-type", "prefix"}
		sort.Strings(names)
		var pairs []string
		for _, name := range names {
			if v := query.Get(name); v != "" || name != "continuation-token" {
				pairs = append(pairs, escapeQuery(name)+"="+escapeQuery(v))
			}
		}
		canonicalRequest := strings.Join([]string{
			http.MethodGet, canonicalURI, strings.Join(pairs, "&"), canonicalHeaders, signedHeaders, payloadHex,
		}, "\n")
		scope := now.Format("20060102") + "/" + s.cfg.Region + "/s3/aws4_request"
		canonicalHash := sha256.Sum256([]byte(canonicalRequest))
		stringToSign := "AWS4-HMAC-SHA256\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(canonicalHash[:])
		kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), now.Format("20060102"))
		kRegion := hmacSHA256(kDate, s.cfg.Region)
		kService := hmacSHA256(kRegion, "s3")
		kSigning := hmacSHA256(kService, "aws4_request")
		signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.cfg.AccessKey+"/"+scope+
			", SignedHeaders="+signedHeaders+", Signature="+signature)

		resp, err := s.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("blobstore list: %w", err)
		}
		limit := s.cfg.MaxReadBytes
		if limit <= 0 {
			limit = defaultMaxReadBytes
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			return nil, fmt.Errorf("blobstore list: response exceeds %d bytes", limit)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("blobstore list: status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
		}
		var page listPage
		if err := xml.Unmarshal(data, &page); err != nil {
			return nil, fmt.Errorf("blobstore list: parse response: %w", err)
		}
		for _, c := range page.Contents {
			out = append(out, Object{Key: strings.TrimPrefix(c.Key, s.cfg.Prefix), LastModified: c.LastModified, Size: c.Size})
		}
		if !page.IsTruncated {
			return out, nil
		}
		if page.NextContinuationToken == "" {
			return nil, fmt.Errorf("blobstore list: truncated page without continuation token")
		}
		token = page.NextContinuationToken
	}
}

func (s *s3Store) bucketURL() (string, string) {
	if s.cfg.Endpoint != "" {
		return s.cfg.Endpoint + "/" + s.cfg.Bucket + "/", "/" + s.cfg.Bucket + "/"
	}
	host := s.cfg.Bucket + ".s3." + s.cfg.Region + ".amazonaws.com"
	return "https://" + host + "/", "/"
}

func escapeQuery(v string) string {
	return strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
}
