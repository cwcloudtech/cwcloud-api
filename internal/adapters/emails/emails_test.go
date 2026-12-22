package emails

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"reflect"
	"strings"
	"testing"

	"cwcloud-api/internal/py"
)

// delivery is what the fake SMTP server received.
type delivery struct {
	from, login string
	secure      bool
	to          []string
	raw         []byte
}

// fakeSMTP refuses the recipients which contain "refused", and accepts the login of
// PLAIN and LOGIN but not the one of CRAM-MD5.
func fakeSMTP(t *testing.T, security, auth string) (host, port string, received func() *delivery) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1)}, &x509.Certificate{SerialNumber: big.NewInt(1)}, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	settings := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan *delivery, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		d := &delivery{secure: security == "ssl"}
		var last *delivery
		defer func() { done <- last }()
		if d.secure {
			conn = tls.Server(conn, settings)
		}
		r := bufio.NewReader(conn)
		say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		read := func() string { s, _ := r.ReadString('\n'); return strings.TrimSpace(s) }
		address := func(s string) string { return s[strings.Index(s, "<")+1 : strings.Index(s, ">")] }
		plain := func(s string) string { b, _ := base64.StdEncoding.DecodeString(s); return string(b) }
		say("220 fake")
		for {
			line := read()
			switch verb, rest, _ := strings.Cut(line, " "); strings.ToUpper(verb) {
			case "":
				return
			case "EHLO":
				if security == "starttls" && !d.secure {
					say("250-fake\r\n250 STARTTLS")
				} else if auth != "" {
					say("250-fake\r\n250 AUTH " + auth)
				} else {
					say("250 fake")
				}
			case "STARTTLS":
				say("220 go")
				conn = tls.Server(conn, settings)
				r, d.secure = bufio.NewReader(conn), true
			case "AUTH":
				switch mechanism, arg, _ := strings.Cut(rest, " "); mechanism {
				case "CRAM-MD5":
					say("334 " + base64.StdEncoding.EncodeToString([]byte("challenge")))
					read()
					say("535 no")
				case "PLAIN":
					d.login = plain(arg)
					say("235 ok")
				case "LOGIN":
					say("334 UGFzc3dvcmQ6")
					d.login = plain(arg) + "/" + plain(read())
					say("235 ok")
				}
			case "MAIL":
				d.from = address(line)
				say("250 ok")
			case "RCPT":
				if a := address(line); strings.Contains(a, "refused") {
					say("550 5.1.1 no such user")
				} else {
					d.to = append(d.to, a)
					say("250 ok")
				}
			case "DATA":
				say("354 go")
				for {
					s, err := r.ReadString('\n')
					if err != nil || s == ".\r\n" {
						break
					}
					d.raw = append(d.raw, strings.TrimPrefix(s, ".")...)
				}
				last = d
				say("250 queued")
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	host, port, _ = net.SplitHostPort(l.Addr().String())
	return host, port, func() *delivery { return <-done }
}

// read is a received message, in the form of the expected ones.
func read(t *testing.T, d *delivery) any {
	t.Helper()
	m, err := mail.ReadMessage(bytes.NewReader(d.raw))
	if err != nil {
		t.Fatalf("%v in %s", err, d.raw)
	}
	for line := range strings.SplitSeq(string(d.raw), "\r\n") {
		if len(line) > 998 || strings.Contains(line, "\n") {
			t.Errorf("invalid line in the message: %q", line)
		}
	}
	headers := py.Dict{}
	for _, h := range []string{"From", "To", "Cc", "Reply-To"} {
		l := []any{}
		if v := m.Header.Get(h); v != "" {
			addresses, err := mail.ParseAddressList(v)
			if err != nil {
				t.Fatalf("%s: %v", v, err)
			}
			for _, a := range addresses {
				l = append(l, []any{a.Name, a.Address})
			}
		}
		headers[h] = l
	}
	decode := func(encoding string, r io.Reader) []byte {
		switch encoding {
		case "base64":
			r = base64.NewDecoder(base64.StdEncoding, r)
		case "quoted-printable":
			r = quotedprintable.NewReader(r)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	var html []byte
	files := []any{}
	kind, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	if kind != "multipart/mixed" {
		html = decode(m.Header.Get("Content-Transfer-Encoding"), m.Body)
	} else {
		r := multipart.NewReader(m.Body, params["boundary"])
		for i := 0; ; i++ {
			p, err := r.NextRawPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			b := decode(p.Header.Get("Content-Transfer-Encoding"), p)
			partKind, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
			if i == 0 {
				kind, html = partKind, b
				continue
			}
			files = append(files, py.Dict{"name": p.FileName(), "type": partKind, "data": base64.StdEncoding.EncodeToString(b)})
		}
	}
	to := []any{}
	for _, a := range d.to {
		to = append(to, a)
	}
	text := strings.TrimRight(strings.ReplaceAll(string(html), "\r\n", "\n"), "\n")
	return py.Dict{"from": d.from, "to": to, "subject": subject, "headers": headers, "bcc": nil, "html": text, "type": kind, "files": files}
}

func normalized(t *testing.T, v any) any {
	t.Helper()
	n, err := py.Normalize(v)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The payloads and the answers are those of the former Python implementation, for the
// same emails.
func TestParity(t *testing.T) {
	b, err := os.ReadFile("testdata/emails.json")
	if err != nil {
		t.Fatal(err)
	}
	cases, err := py.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	defer func(v string) { Expeditor = v }(Expeditor)
	Expeditor = "cloud@changeit.com"
	var payload any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		payload, _ = py.Decode(b)
		switch {
		case r.URL.Path == "/sendgrid" && r.Header.Get("Authorization") == "Bearer k":
			w.WriteHeader(http.StatusAccepted)
		case r.URL.Path != "/smtp/email" || r.Header.Get("api-key") != "k":
			w.WriteHeader(http.StatusUnauthorized)
		case strings.Contains(py.Str(py.AsDict(payload)["to"]), "refused"):
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"message": "refused"}`)
		default:
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"messageId": "1"}`)
		}
	}))
	defer srv.Close()

	for i, v := range py.AsList(cases) {
		c := py.AsDict(v)
		check := func(what string, got, want any) {
			if got, want := normalized(t, got), normalized(t, want); !reflect.DeepEqual(got, want) {
				t.Errorf("case %d, %s\n got %s\nwant %s", i, what, py.MustDumps(got), py.MustDumps(want))
			}
		}
		send := func(name string, a Adapter) {
			answer := a.Send(context.Background(), normalized(t, c["email"]).(py.Dict))
			delete(answer, "cid")
			check(name+" answer", answer, c[name+"_answer"])
		}
		send("brevo", &brevo{key: "k", url: srv.URL})
		check("brevo", payload, c["brevo"])
		send("sendgrid", &sendgrid{key: "k", url: srv.URL + "/sendgrid"})
		check("sendgrid", payload, c["sendgrid"])
		host, port, received := fakeSMTP(t, "none", "")
		send("smtp", &smtpAdapter{host: host, port: port, security: "none"})
		if d := received(); d != nil {
			check("smtp", read(t, d), c["smtp"])
		} else {
			check("smtp", nil, c["smtp"])
		}
	}
}

func TestSMTPSecurity(t *testing.T) {
	for _, c := range []struct{ security, auth, login string }{
		{"starttls", "CRAM-MD5 PLAIN LOGIN", "\x00me\x00pass"},
		{"ssl", "LOGIN", "me/pass"},
		{"none", "PLAIN", "\x00me\x00pass"},
	} {
		host, port, received := fakeSMTP(t, c.security, c.auth)
		a := &smtpAdapter{host: host, port: port, username: "me", password: "pass", security: c.security}
		if r := a.Send(context.Background(), py.Dict{"to": "a@example.com", "subject": "s", "content": "x"}); r["status"] != "ok" {
			t.Fatalf("%s: %v", c.security, r)
		}
		if d := received(); d == nil || d.login != c.login || d.secure != (c.security != "none") {
			t.Errorf("%s: %+v", c.security, d)
		}
	}

	// never in clear when the TLS was asked
	host, port, received := fakeSMTP(t, "none", "PLAIN")
	r := (&smtpAdapter{host: host, port: port, username: "me", password: "pass", security: "starttls"}).Send(context.Background(), py.Dict{"to": "a@example.com", "subject": "s", "content": "x"})
	if d := received(); r["status"] != "ko" || d != nil {
		t.Errorf("sent without TLS: %v %+v", r, d)
	}
}

func TestSendgridError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "private detail", http.StatusForbidden) }))
	defer srv.Close()
	r := (&sendgrid{key: "k", url: srv.URL}).Send(context.Background(), py.Dict{"to": "a@example.com", "subject": "s", "content": "x"})
	if r["status"] != "ko" || r["error"] != "HTTP Error 403: Forbidden" {
		t.Error(r)
	}
}
