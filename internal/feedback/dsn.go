package feedback

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
)

// DSNBounce is one failed (or delayed) recipient extracted from a
// message/delivery-status report, plus the herald email id recovered from
// the returned original headers.
type DSNBounce struct {
	EmailID     string
	Recipient   string
	Action      string // failed | delayed | delivered | ...
	Status      string // enhanced status, e.g. "5.1.1"
	Diagnostic  string
	RemoteMTA   string
	OriginalMID string // the raw Message-ID value, for debugging
}

// parseRecipientBlock reads one per-recipient field block from a
// message/delivery-status body. Blocks are separated by blank lines.
func parseRecipientBlock(block []string) map[string]string {
	fields := map[string]string{}
	var lastKey string
	for _, line := range block {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if lastKey != "" {
				fields[lastKey] += " " + strings.TrimSpace(line)
			}
			continue
		}
		if i := strings.Index(line, ":"); i > 0 {
			key := strings.ToLower(strings.TrimSpace(line[:i]))
			fields[key] = strings.TrimSpace(line[i+1:])
			lastKey = key
		}
	}
	return fields
}

// recipientAddress pulls the addr-spec out of "rfc822;user@example.com".
func recipientAddress(v string) string {
	if i := strings.Index(v, ";"); i >= 0 {
		v = v[i+1:]
	}
	return strings.ToLower(strings.TrimSpace(v))
}

// parseDeliveryStatusBody parses the message/delivery-status part body into
// per-recipient field maps.
func parseDeliveryStatusBody(body []byte) []map[string]string {
	var blocks [][]string
	var cur []string
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				blocks = append(blocks, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		blocks = append(blocks, cur)
	}
	out := make([]map[string]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, parseRecipientBlock(b))
	}
	return out
}

// messageIDFromHeaders extracts the Message-ID header from a returned
// headers part (message/rfc822-headers or the head of message/rfc822).
func messageIDFromHeaders(raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	return msg.Header.Get("Message-ID")
}

// DSNBounces reports whether raw is a delivery-status report and, if so,
// the per-recipient results plus the original message id. It returns
// ok=false for anything that is not a parseable DSN — ordinary inbound is
// none of its business.
func DSNBounces(raw []byte) (bounces []DSNBounce, ok bool) {
	hdr, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	mediaType, params, err := mime.ParseMediaType(hdr.Header.Get("Content-Type"))
	if err != nil {
		return nil, false
	}
	// The report must declare itself a delivery-status report.
	if mediaType != "multipart/report" || params["report-type"] != "delivery-status" {
		return nil, false
	}
	mr := multipart.NewReader(hdr.Body, params["boundary"])
	var statusBlocks []map[string]string
	var originalMID string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		ct, cp, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		switch {
		case ct == "message/delivery-status" || (ct == "text/plain" && cp["report-type"] == "delivery-status"):
			data, err := io.ReadAll(io.LimitReader(part, 4<<20))
			if err == nil {
				statusBlocks = append(statusBlocks, parseDeliveryStatusBody(data)...)
			}
		case strings.HasPrefix(ct, "message/rfc822") || ct == "text/rfc822-headers":
			data, err := io.ReadAll(io.LimitReader(part, 4<<20))
			if err == nil && originalMID == "" {
				originalMID = messageIDFromHeaders(data)
			}
		}
		part.Close()
	}
	if len(statusBlocks) == 0 {
		return nil, false
	}
	emailID := emailIDFromMessageID(originalMID)
	for _, f := range statusBlocks {
		action := strings.ToLower(f["action"])
		if action != "failed" && action != "delayed" {
			continue
		}
		recipient := ""
		if v := f["final-recipient"]; v != "" {
			recipient = recipientAddress(v)
		} else if v := f["original-recipient"]; v != "" {
			recipient = recipientAddress(v)
		}
		bounces = append(bounces, DSNBounce{
			EmailID:     emailID,
			Recipient:   recipient,
			Action:      action,
			Status:      f["status"],
			Diagnostic:  f["diagnostic-code"],
			RemoteMTA:   f["remote-mta"],
			OriginalMID: originalMID,
		})
	}
	return bounces, len(bounces) > 0
}
