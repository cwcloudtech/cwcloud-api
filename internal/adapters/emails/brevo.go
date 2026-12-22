package emails

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"cwcloud-api/internal/py"
)

func init() {
	Register("brevo", func() Adapter {
		return &brevo{key: os.Getenv("BREVO_API_KEY"), url: py.Env("BREVO_API_URL", "https://api.brevo.com/v3")}
	})
}

// brevo sends the emails with the API of Brevo.
type brevo struct{ key, url string }

func (b *brevo) IsDisabled(context.Context) bool { return py.IsDisabled(b.key) }

func (b *brevo) payload(email py.Dict) py.Obj {
	list := func(addresses []string) []any {
		l := make([]any, len(addresses))
		for i, a := range addresses {
			l[i] = py.Dict{"email": a}
		}
		return l
	}
	sender := py.Dict{"email": expeditor(email)}
	if py.IsNotEmptyKey(email, "from_name") {
		sender["name"] = email["from_name"]
	}
	p := py.Obj{{K: "sender", V: sender}, {K: "to", V: list(recipients(email, "to"))}, {K: "subject", V: email["subject"]}, {K: "htmlContent", V: email["content"]}}
	for _, field := range []string{"cc", "bcc"} {
		if l := recipients(email, field); len(l) > 0 {
			p = append(p, py.KV{K: field, V: list(l)})
		}
	}
	if py.IsNotEmptyKey(email, "replyto") {
		p = append(p, py.KV{K: "replyTo", V: py.Dict{"email": email["replyto"]}})
	}
	files := []any{}
	for _, a := range attachments(email, "file_name") {
		files = append(files, py.Dict{"content": a.content, "name": a.name})
	}
	if len(files) > 0 {
		p = append(p, py.KV{K: "attachment", V: files})
	}
	return p
}

func (b *brevo) Send(ctx context.Context, email py.Dict) py.Dict {
	if b.IsDisabled(ctx) {
		return sent("brevo", "")
	}
	status, body, err := post(ctx, b.url+"/smtp/email", map[string]string{"api-key": b.key}, b.payload(DedupeRecipients(email)))
	message := fmt.Sprintf("code = %d, body = %s", status, body)
	if err == nil && status >= http.StatusMultipleChoices {
		err = fmt.Errorf("%s", message)
	}
	if err != nil {
		return failed(ctx, "brevo", "BrevoAdapter", err)
	}
	return sent("brevo", message)
}
