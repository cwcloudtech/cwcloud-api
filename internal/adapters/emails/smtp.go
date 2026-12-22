package emails

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5" // #nosec G501 -- the CRAM-MD5 mechanism
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"slices"
	"strings"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/py"
)

func init() {
	Register("smtp", func() Adapter {
		return &smtpAdapter{
			host: os.Getenv("SMTP_HOST"), port: strings.TrimSpace(py.Env("SMTP_PORT", "587")),
			username: os.Getenv("SMTP_USERNAME"), password: os.Getenv("SMTP_PASSWORD"),
			security: strings.ToLower(py.Env("SMTP_SECURITY", "starttls")),
		}
	})
}

// smtpAdapter sends the emails through a SMTP server. security is starttls, ssl or none.
type smtpAdapter struct{ host, port, username, password, security string }

func (s *smtpAdapter) IsDisabled(context.Context) bool { return py.IsDisabled(s.host) }

func (s *smtpAdapter) Send(ctx context.Context, email py.Dict) py.Dict {
	email = DedupeRecipients(email)
	message, err := compose(email)
	if err != nil {
		return failed(ctx, "smtp", "SmtpAdapter", err)
	}
	if s.IsDisabled(ctx) {
		return sent("smtp", "")
	}
	to := slices.Concat(recipients(email, "to"), recipients(email, "cc"), recipients(email, "bcc"))
	refused, err := s.deliver(ctx, expeditor(email), to, message)
	if err != nil {
		return failed(ctx, "smtp", "SmtpAdapter", err)
	}
	return sent("smtp", "refused = "+refused.String())
}

// header is a line of a message, folded at its spaces.
func header(name, value string) (string, error) {
	if strings.ContainsAny(value, "\r\n") {
		return "", errors.New("Header values may not contain linefeed or carriage return characters")
	}
	line, out := name+":", ""
	for _, word := range strings.Split(mime.QEncoding.Encode("utf-8", value), " ") {
		if len(line)+1+len(word) > 76 && line != name+":" && word != "" {
			out += line + "\r\n"
			line = ""
		}
		line += " " + word
	}
	return out + line + "\r\n", nil
}

// addresses keeps the ones it can't read as they are.
func addresses(l []string) string {
	out := make([]string, len(l))
	for i, a := range l {
		name, address := parseAddress(a)
		out[i] = address
		if name != "" {
			out[i] = (&mail.Address{Name: name, Address: address}).String()
		}
	}
	return strings.Join(out, ", ")
}

func compose(email py.Dict) ([]byte, error) {
	from := addresses([]string{expeditor(email)})
	if py.IsNotEmptyKey(email, "from_name") {
		from = (&mail.Address{Name: py.Str(email["from_name"]), Address: expeditor(email)}).String()
	}
	fields := [][2]string{{"Subject", py.AsStr(email["subject"])}, {"From", from}, {"To", addresses(recipients(email, "to"))}}
	if cc := recipients(email, "cc"); len(cc) > 0 {
		fields = append(fields, [2]string{"Cc", addresses(cc)})
	}
	if py.IsNotEmptyKey(email, "replyto") {
		fields = append(fields, [2]string{"Reply-To", addresses([]string{py.Str(email["replyto"])})})
	}
	var b bytes.Buffer
	for _, f := range fields {
		h, err := header(f[0], f[1])
		if err != nil {
			return nil, err
		}
		b.WriteString(h)
	}
	b.WriteString("MIME-Version: 1.0\r\n")

	var html bytes.Buffer
	q := quotedprintable.NewWriter(&html)
	_, _ = q.Write([]byte(py.AsStr(email["content"])))
	_ = q.Close()
	const htmlType, encoding = `text/html; charset="utf-8"`, "quoted-printable"

	files := attachments(email, "mime_type", "file_name")
	if len(files) == 0 {
		fmt.Fprintf(&b, "Content-Type: %s\r\nContent-Transfer-Encoding: %s\r\n\r\n", htmlType, encoding)
		b.Write(html.Bytes())
		return b.Bytes(), nil
	}
	w := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=\"%s\"\r\n\r\n", w.Boundary())
	part, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {htmlType}, "Content-Transfer-Encoding": {encoding}})
	if err != nil {
		return nil, err
	}
	_, _ = part.Write(html.Bytes())
	for _, f := range files {
		content, err := lenientBase64(f.content)
		if err != nil {
			return nil, err
		}
		mimeType := f.mimeType
		if main, sub, _ := strings.Cut(mimeType, "/"); sub == "" {
			mimeType = main + "/octet-stream"
		}
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": f.name})
		if disposition == "" || strings.ContainsAny(mimeType, "\r\n") {
			return nil, errors.New("invalid attachment")
		}
		part, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {mimeType}, "Content-Transfer-Encoding": {"base64"}, "Content-Disposition": {disposition}})
		if err != nil {
			return nil, err
		}
		text := base64.StdEncoding.EncodeToString(content)
		for len(text) > 76 {
			_, _ = part.Write([]byte(text[:76] + "\r\n"))
			text = text[76:]
		}
		_, _ = part.Write([]byte(text))
	}
	err = w.Close()
	return b.Bytes(), err
}

// lenientBase64 ignores what isn't in the alphabet, like the line breaks.
func lenientBase64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r|0x20 >= 'a' && r|0x20 <= 'z') || strings.ContainsRune("+/=", r) {
			return r
		}
		return -1
	}, s)
	return base64.StdEncoding.DecodeString(s)
}

// smtpError reads like the exceptions of smtplib, which are part of the answers.
type smtpError struct{ text string }

func (e *smtpError) Error() string { return e.text }

func smtpFailure(err error, more string) error {
	var t *textproto.Error
	if errors.As(err, &t) {
		return &smtpError{fmt.Sprintf("(%d, %s%s)", t.Code, bytesRepr(t.Msg), more)}
	}
	return err
}

// refusals are the recipients the server refused, and why.
type refusals []string

func (r refusals) String() string { return "{" + strings.Join(r, ", ") + "}" }

// steady renews the deadline at each operation: the timeout is the one of a silent
// server, whatever the size of the message.
type steady struct {
	net.Conn
	timeout time.Duration
}

func (c steady) Read(b []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(b)
}

func (c steady) Write(b []byte) (int, error) {
	_ = c.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(b)
}

func (s *smtpAdapter) deliver(ctx context.Context, from string, to []string, message []byte) (refusals, error) {
	timeout := time.Duration(config.HTTPTimeout) * time.Second
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", net.JoinHostPort(s.host, s.port))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn = steady{conn, timeout}
	// Many internal relays have a self-signed certificate: as ever, it isn't checked.
	settings := &tls.Config{ServerName: s.host, InsecureSkipVerify: true} // #nosec G402
	if s.security == "ssl" {
		conn = tls.Client(conn, settings)
	}
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return nil, smtpFailure(err, "")
	}
	if name, err := os.Hostname(); err == nil && strings.Contains(name, ".") {
		if err := c.Hello(name); err != nil {
			return nil, smtpFailure(err, "")
		}
	}
	if s.security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return nil, errors.New("STARTTLS extension not supported by server.")
		}
		if err := c.StartTLS(settings); err != nil {
			return nil, smtpFailure(err, "")
		}
	}
	if py.IsEnabled(s.username) && py.IsEnabled(s.password) {
		if err := s.login(c); err != nil {
			return nil, err
		}
	}
	_, sender := parseAddress(from)
	if err := c.Mail(sender); err != nil {
		return nil, smtpFailure(err, ", '"+from+"'")
	}
	refused := refusals{}
	for _, a := range to {
		_, address := parseAddress(a)
		err := c.Rcpt(address)
		var t *textproto.Error
		if errors.As(err, &t) && t.Code != 421 {
			refused = append(refused, fmt.Sprintf("'%s': (%d, %s)", a, t.Code, bytesRepr(t.Msg)))
		} else if err != nil {
			return nil, smtpFailure(err, "")
		}
	}
	if len(refused) == len(to) {
		return nil, &smtpError{refused.String()}
	}
	w, err := c.Data()
	if err != nil {
		return nil, smtpFailure(err, "")
	}
	if _, err := w.Write(message); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, smtpFailure(err, "")
	}
	// the message is accepted: whatever comes next isn't a failure
	_ = c.Quit()
	return refused, nil
}

// login tries the mechanisms of the server one after the other: some advertise ones
// they don't really support.
func (s *smtpAdapter) login(c *smtp.Client) error {
	ok, offered := c.Extension("AUTH")
	if !ok {
		return errors.New("SMTP AUTH extension not supported by server.")
	}
	b64 := func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) }
	command := func(format string, a ...any) (int, string, error) {
		id, err := c.Text.Cmd(format, a...)
		if err != nil {
			return 0, "", err
		}
		c.Text.StartResponse(id)
		defer c.Text.EndResponse(id)
		return c.Text.ReadResponse(0)
	}
	last := errors.New("No suitable authentication method found.")
	for _, mechanism := range []string{"CRAM-MD5", "PLAIN", "LOGIN"} {
		if !slices.Contains(strings.Fields(offered), mechanism) {
			continue
		}
		var code int
		var answer string
		var err error
		switch mechanism {
		case "CRAM-MD5":
			if code, answer, err = command("AUTH CRAM-MD5"); err == nil && code == 334 {
				challenge, _ := base64.StdEncoding.DecodeString(answer)
				h := hmac.New(md5.New, []byte(s.password))
				h.Write(challenge)
				code, answer, err = command("%s", b64(s.username+" "+hex.EncodeToString(h.Sum(nil))))
			}
		case "PLAIN":
			code, answer, err = command("AUTH PLAIN %s", b64("\x00"+s.username+"\x00"+s.password))
		case "LOGIN":
			if code, answer, err = command("AUTH LOGIN %s", b64(s.username)); err == nil && code == 334 {
				code, answer, err = command("%s", b64(s.password))
			}
		}
		if err != nil {
			return err
		}
		if code == 235 || code == 503 {
			return nil
		}
		last = smtpFailure(&textproto.Error{Code: code, Msg: answer}, "")
	}
	return last
}
