package blobstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Config selects an S3-compatible endpoint. Endpoint set means path-style
// addressing against that endpoint (MinIO, R2, custom gateways); empty means
// AWS S3 virtual-hosted style derived from Region.
type Config struct {
	Endpoint  string // e.g. https://<account>.r2.cloudflarestorage.com or http://127.0.0.1:9000
	Region    string // default us-east-1
	Bucket    string
	AccessKey string
	SecretKey string
	Prefix    string // optional key prefix, trailing slash normalized
	HTTP      *http.Client
}

type s3Store struct {
	cfg    Config
	client *http.Client
	now    func() time.Time
}

// NewS3 validates cfg and returns a Store. No network call is made.
func NewS3(cfg Config) (Store, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("blobstore: bucket is not set")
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
	client := cfg.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	return &s3Store{cfg: cfg, client: client, now: time.Now}, nil
}

func (s *s3Store) objectURL(key string) (string, string) {
	full := s.cfg.Prefix + key
	escaped := escapeKey(full)
	if s.cfg.Endpoint != "" {
		return s.cfg.Endpoint + "/" + s.cfg.Bucket + "/" + escaped, "/" + s.cfg.Bucket + "/" + escaped
	}
	host := s.cfg.Bucket + ".s3." + s.cfg.Region + ".amazonaws.com"
	return "https://" + host + "/" + escaped, "/" + escaped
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
	rawURL, canonicalURI := s.objectURL(key)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("blobstore %s %s: %w", strings.ToLower(method), key, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<62))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound && method == http.MethodGet {
		return nil, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("blobstore %s %s: status %d: %s", strings.ToLower(method), key, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, nil
}

func (s *s3Store) Put(ctx context.Context, key string, data []byte) error {
	_, err := s.do(ctx, http.MethodPut, key, data)
	return err
}

func (s *s3Store) Get(ctx context.Context, key string) ([]byte, error) {
	return s.do(ctx, http.MethodGet, key, nil)
}

func (s *s3Store) Delete(ctx context.Context, key string) error {
	_, err := s.do(ctx, http.MethodDelete, key, nil)
	return err
}
