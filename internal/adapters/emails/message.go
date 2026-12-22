package emails

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// What the providers share.

const maxAnswer = 1 << 20

var client = &http.Client{Timeout: time.Duration(config.HTTPTimeout) * time.Second}

func expeditor(email py.Dict) string { return py.Str(py.GetOrElse(email, "from", Expeditor)) }

// recipients are the addresses of a field of a deduplicated email.
func recipients(email py.Dict, field string) []string {
	l, _ := email[field].([]string)
	if len(l) == 0 && field == "to" {
		return []string{Expeditor}
	}
	return l
}

// attachments are the "attachment" and "attachments" of the email which have a content
// and the required keys.
func attachments(email py.Dict, required ...string) []attachment {
	all := []any{}
	if py.IsNotEmptyKey(email, "attachment") {
		all = append(all, email["attachment"])
	}
	switch l := email["attachments"].(type) {
	case []any:
		all = append(all, l...)
	case []py.Dict:
		for _, a := range l {
			all = append(all, a)
		}
	}
	out := []attachment{}
next:
	for _, a := range all {
		d := py.AsDict(a)
		content := py.GetOrElse(d, "content", py.GetOrElse(d, "b64", nil))
		if content == nil {
			continue
		}
		for _, k := range required {
			if py.IsEmptyKey(d, k) {
				continue next
			}
		}
		out = append(out, attachment{content: py.Str(content), name: py.Str(d["file_name"]), mimeType: py.AsStr(d["mime_type"])})
	}
	return out
}

// attachment has its content in base64.
type attachment struct{ content, name, mimeType string }

// parseAddress splits "Name <address>".
func parseAddress(s string) (name, address string) {
	if !strings.Contains(s, "<") {
		return "", s
	}
	if a, err := mail.ParseAddress(s); err == nil {
		return a.Name, a.Address
	}
	return "", s
}

func sent(adapter, message string) py.Dict {
	return py.Dict{"status": "ok", "adapter": adapter, "message": message}
}

func failed(ctx context.Context, adapter, name string, err error) py.Dict {
	logger.Errorf(ctx, "[%s][send] unexpected error : type = %T, msg = %v", name, err, err)
	return py.Dict{"status": "ko", "adapter": adapter, "i18n_code": "third_part_email_error", "http_code": 500, "error": err.Error(), "cid": cid.Get(ctx)}
}

// post sends a JSON payload, and returns the status and the body of the answer.
func post(ctx context.Context, url string, headers map[string]string, payload any) (int, string, error) {
	b, err := py.JSON(payload)
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(b)))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	return resp.StatusCode, string(answer), err
}

// bytesRepr is Python's repr() of some bytes, found in the messages of the answers.
func bytesRepr(s string) string {
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte('b')
	b.WriteByte(quote)
	for i := range len(s) {
		switch c := s[i]; {
		case c == quote || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\x%02x`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte(quote)
	return b.String()
}
