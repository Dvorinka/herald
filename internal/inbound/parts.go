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
	"strings"
)

// Part is one node of a message's MIME tree, derived from the stored raw
// bytes at read time. Paths follow the usual numbering: the root is "",
// its children are "1", "2", and a nested alternative's children are
// "1.1", "1.2". SizeBytes is the length of the part's body bytes.
type Part struct {
	Path        string
	ContentType string
	Charset     *string
	Filename    *string
	SizeBytes   int
	Depth       int
	Error       *string
}

const maxPartDepth = 20

// Parts walks the MIME tree of a stored message. A message whose headers
// cannot be read at all yields no parts; the parse error that describes it
// already rides on the message itself.
func Parts(raw []byte) []Part {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil
	}
	var out []Part
	walkPart(textproto.MIMEHeader(msg.Header), body, "", 0, &out)
	return out
}

func walkPart(header textproto.MIMEHeader, body []byte, path string, depth int, out *[]Part) {
	mediaType, params, ctErr := contentTypeOf(header)
	part := Part{Path: path, ContentType: mediaType, SizeBytes: len(body), Depth: depth}
	if cs := params["charset"]; cs != "" {
		part.Charset = &cs
	}
	if fn := filenameOf(header, params); fn != "" {
		part.Filename = &fn
	}
	setErr := func(msg string) {
		part.Error = &msg
	}
	if ctErr != "" {
		setErr(ctErr)
	}
	*out = append(*out, part)
	self := len(*out) - 1

	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			setErr("Missing boundary")
			(*out)[self] = part
			return
		}
		if depth >= maxPartDepth {
			setErr("Nested too deep")
			(*out)[self] = part
			return
		}
		mr := multipart.NewReader(bytes.NewReader(body), boundary)
		for i := 1; ; i++ {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			child := strings.TrimPrefix(path+".", ".") + itoa(i)
			if path == "" {
				child = itoa(i)
			}
			walkPart(p.Header, b, child, depth+1, out)
		}
		return
	}

	switch strings.ToLower(strings.TrimSpace(header.Get("Content-Transfer-Encoding"))) {
	case "base64":
		compact := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, string(body))
		if _, err := base64.StdEncoding.DecodeString(compact); err != nil {
			setErr("Invalid base64")
			(*out)[self] = part
		}
	case "quoted-printable":
		if _, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(body))); err != nil {
			setErr("Invalid quoted-printable")
			(*out)[self] = part
		}
	}
}

func contentTypeOf(header textproto.MIMEHeader) (string, map[string]string, string) {
	ct := strings.TrimSpace(header.Get("Content-Type"))
	if ct == "" {
		return "text/plain", nil, ""
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0])), nil, "Malformed Content-Type"
	}
	return mt, params, ""
}

func filenameOf(header textproto.MIMEHeader, ctParams map[string]string) string {
	if _, params, err := mime.ParseMediaType(header.Get("Content-Disposition")); err == nil {
		if fn := params["filename"]; fn != "" {
			return fn
		}
	}
	return ctParams["name"]
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}
