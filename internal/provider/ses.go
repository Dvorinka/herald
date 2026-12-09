package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

// NewSES uses SES's SMTP interface. The password is the SigV4-derived value
// documented for SES SMTP credentials; herald never calls AWS's control plane.
func NewSES(region, accessKey, secretKey string) (*SMTP, error) {
	if region == "" || accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("ses needs HERALD_SES_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
	}
	return NewSMTP("ses", SMTPConfig{
		Host: "email-smtp." + region + ".amazonaws.com", Port: 587,
		Username: accessKey, Password: sesSMTPPassword(region, secretKey), Security: "starttls",
	})
}

func sesSMTPPassword(region, secret string) string {
	hmacSHA256 := func(key []byte, data string) []byte {
		h := hmac.New(sha256.New, key)
		_, _ = h.Write([]byte(data))
		return h.Sum(nil)
	}
	kDate := hmacSHA256([]byte("AWS4"+secret), "11111111")
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "ses")
	kTerminal := hmacSHA256(kService, "aws4_request")
	sig := hmacSHA256(kTerminal, "SendRawEmail")
	return base64.StdEncoding.EncodeToString(append([]byte{4}, sig...))
}
