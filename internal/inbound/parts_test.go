package inbound

import "testing"

func TestPartsPlainMessage(t *testing.T) {
	parts := Parts([]byte("From: a@example.com\r\nSubject: hi\r\n\r\nbody"))
	if len(parts) != 1 || parts[0].Path != "" || parts[0].ContentType != "text/plain" || parts[0].SizeBytes != 4 || parts[0].Error != nil {
		t.Fatalf("plain parts %+v", parts)
	}
}

func TestPartsMissingBoundary(t *testing.T) {
	parts := Parts([]byte("From: a@example.com\r\nContent-Type: multipart/mixed\r\n\r\nbody"))
	if len(parts) != 1 || parts[0].Error == nil || *parts[0].Error != "Missing boundary" {
		t.Fatalf("missing-boundary parts %+v", parts)
	}
}
