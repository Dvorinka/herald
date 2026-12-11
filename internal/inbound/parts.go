package inbound

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
)

// Part is one node of a message's MIME tree, as listed on the inbound
// detail read. Body holds the transfer-decoded leaf bytes when the caller
// asked for that part (see PartBody); listings leave it nil.
type Part struct {
	Path        string
	ContentType string
	SizeBytes   int64
	Depth       int
	Filename    *string
	Error       *string
	Body        []byte
}

// maxParts bounds the tree walk so a pathological stored message cannot
// make a detail read allocate without limit. Accepted mail is already
// size-capped; this only guards the node count.
const maxParts = 512

// Parts walks the MIME tree of raw and lists every part. The root is path
// "" at depth 0; children of a multipart are numbered from 1, and a nested
// part's path joins its ancestors ("1.2" is the second child of the first).
// Leaf sizes are transfer-decoded byte counts; a multipart's size is the
// sum of its leaves.
func Parts(raw []byte) []Part {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		x := err.Error()
		return []Part{{Path: "", ContentType: "text/plain", SizeBytes: int64(len(raw)), Error: &x}}
	}
	var out []Part
	walkPart(&out, textproto.MIMEHeader(msg.Header), msg.Body, "", 0, "")
	return out
}

// maxBodyBytes bounds one parsed body carried on the detail read; a part
// larger than this is omitted (the raw message stays downloadable).
const maxBodyBytes = 2 << 20

// Bodies returns the first text/plain and first text/html leaf bodies,
// transfer-decoded. Empty when the message has no such part (or it is over
// maxBodyBytes).
func Bodies(raw []byte) (text, html string) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "", ""
	}
	var out []Part
	walkPart(&out, textproto.MIMEHeader(msg.Header), msg.Body, "", 0, "*")
	for _, p := range out {
		if p.Body == nil || len(p.Body) > maxBodyBytes {
			continue
		}
		switch p.ContentType {
		case "text/plain":
			if text == "" {
				text = string(p.Body)
			}
		case "text/html":
			if html == "" {
				html = string(p.Body)
			}
		}
	}
	return text, html
}

// AuthResults reads the SPF/DKIM/DMARC verdicts from the message's
// Authentication-Results header(s), first verdict per method wins. Methods
// absent from the header, or with a verdict outside the AuthResult enum
// (neutral, policy, temperror, …), read "none".
func AuthResults(raw []byte) (spf, dkim, dmarc string) {
	spf, dkim, dmarc = "none", "none", "none"
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, v := range msg.Header["Authentication-Results"] {
		for _, tok := range strings.FieldsFunc(v, func(r rune) bool { return r == ';' || r == ' ' || r == '\t' }) {
			k, val, ok := strings.Cut(tok, "=")
			if !ok {
				continue
			}
			k = strings.ToLower(k)
			if seen[k] || (k != "spf" && k != "dkim" && k != "dmarc") {
				continue
			}
			seen[k] = true
			val = strings.ToLower(val)
			if val != "pass" && val != "fail" && val != "softfail" {
				val = "none"
			}
			switch k {
			case "spf":
				spf = val
			case "dkim":
				dkim = val
			case "dmarc":
				dmarc = val
			}
		}
	}
	return
}

// PartBody returns the transfer-decoded bytes of the attachment part at
// path. ok is false when no part carries that path or the part has no
// filename — only attachments are downloadable.
func PartBody(raw []byte, path string) (Part, bool) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return Part{}, false
	}
	var out []Part
	walkPart(&out, textproto.MIMEHeader(msg.Header), msg.Body, "", 0, path)
	for _, p := range out {
		if p.Path == path && p.Filename != nil {
			return p, true
		}
	}
	return Part{}, false
}

// walkPart appends the part at path and, for multiparts, recurses into its
// children. When collect matches a leaf's path, its decoded body is kept.
func walkPart(out *[]Part, hdr textproto.MIMEHeader, body io.Reader, path string, depth int, collect string) {
	if len(*out) >= maxParts {
		return
	}
	ct, params := mediaType(hdr)
	*out = append(*out, Part{Path: path, ContentType: ct, Depth: depth, Filename: hdrFilename(hdr, params)})
	idx := len(*out) - 1
	if strings.HasPrefix(ct, "multipart/") {
		mr := multipart.NewReader(body, params["boundary"])
		for i := 1; ; i++ {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			walkPart(out, p.Header, p, joinPath(path, i), depth+1, collect)
			if len(*out) >= maxParts {
				break
			}
		}
		var total int64
		for i := idx + 1; i < len(*out); i++ {
			if (*out)[i].Depth <= depth {
				break
			}
			if !strings.HasPrefix((*out)[i].ContentType, "multipart/") {
				total += (*out)[i].SizeBytes
			}
		}
		(*out)[idx].SizeBytes = total
		return
	}
	data, derr := decodeBody(hdr, body)
	(*out)[idx].SizeBytes = int64(len(data))
	if collect != "" && path == collect {
		(*out)[idx].Body = data
	}
	if collect == "*" && (*out)[idx].Filename == nil && (ct == "text/plain" || ct == "text/html") {
		(*out)[idx].Body = data
	}
	if derr != nil {
		x := derr.Error()
		(*out)[idx].Error = &x
	}
}

func joinPath(parent string, i int) string {
	n := strconv.Itoa(i)
	if parent == "" {
		return n
	}
	return parent + "." + n
}

func mediaType(hdr textproto.MIMEHeader) (string, map[string]string) {
	ct := hdr.Get("Content-Type")
	if ct == "" {
		return "text/plain", map[string]string{}
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0])), map[string]string{}
	}
	return mt, params
}

func hdrFilename(hdr textproto.MIMEHeader, ctParams map[string]string) *string {
	if cd := hdr.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if name := strings.TrimSpace(params["filename"]); name != "" {
				return &name
			}
		}
	}
	if name := strings.TrimSpace(ctParams["name"]); name != "" {
		return &name
	}
	return nil
}

func decodeBody(hdr textproto.MIMEHeader, body io.Reader) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(hdr.Get("Content-Transfer-Encoding"))) {
	case "base64":
		return io.ReadAll(base64.NewDecoder(base64.StdEncoding, body))
	case "quoted-printable":
		return io.ReadAll(quotedprintable.NewReader(body))
	default:
		return io.ReadAll(body)
	}
}
