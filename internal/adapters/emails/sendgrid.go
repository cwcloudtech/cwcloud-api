package emails

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

func init() {
	Register("sendgrid", func() Adapter {
		return &sendgrid{key: os.Getenv("SENDGRID_API_KEY"), url: "https://api.sendgrid.com/v3/mail/send"}
	})
}

// sendgrid sends the emails with the API of Twilio SendGrid.
type sendgrid struct{ key, url string }

func (s *sendgrid) IsDisabled(context.Context) bool { return py.IsDisabled(s.key) }

func (s *sendgrid) payload(email py.Dict) py.Obj {
	address := func(a string) py.Dict {
		name, address := parseAddress(a)
		d := py.Dict{"email": address}
		if name != "" {
			d["name"] = name
		}
		return d
	}
	from := address(expeditor(email))
	if py.IsNotEmptyKey(email, "from_name") {
		from["name"] = email["from_name"]
	}
	to := py.Dict{}
	for _, field := range []string{"to", "cc", "bcc"} {
		l := []any{}
		for _, a := range recipients(email, field) {
			l = append(l, address(a))
		}
		if len(l) > 0 {
			to[field] = l
		}
	}
	content := py.Dict{"type": "text/html"}
	if email["content"] != nil {
		content["value"] = email["content"]
	}
	p := py.Obj{{K: "from", V: from}, {K: "subject", V: email["subject"]}, {K: "personalizations", V: []any{to}}, {K: "content", V: []any{content}}}
	files := []any{}
	for _, a := range attachments(email, "mime_type", "file_name") {
		files = append(files, py.Dict{"content": a.content, "type": a.mimeType, "filename": a.name, "disposition": "attachment", "content_id": a.name})
	}
	// as the library of SendGrid does
	slices.Reverse(files)
	if len(files) > 0 {
		p = append(p, py.KV{K: "attachments", V: files})
	}
	if py.IsNotEmptyKey(email, "replyto") {
		p = append(p, py.KV{K: "reply_to", V: address(py.Str(email["replyto"]))})
	}
	return p
}

func (s *sendgrid) Send(ctx context.Context, email py.Dict) py.Dict {
	if s.IsDisabled(ctx) {
		return sent("sendgrid", "")
	}
	status, body, err := post(ctx, s.url, map[string]string{"Authorization": "Bearer " + s.key}, s.payload(DedupeRecipients(email)))
	if err == nil && status >= http.StatusBadRequest {
		// the reason is only in the logs
		logger.Quiet(ctx, logger.ERROR, "[SendgridAdapter][send] body = "+body)
		err = fmt.Errorf("HTTP Error %d: %s", status, http.StatusText(status))
	}
	if err != nil {
		return failed(ctx, "sendgrid", "SendgridAdapter", err)
	}
	return sent("sendgrid", fmt.Sprintf("code = %d, body = %s", status, bytesRepr(body)))
}
