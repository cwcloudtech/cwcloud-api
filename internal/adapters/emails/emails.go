// Package emails sends the emails. The implementation is chosen by adapters.emails
// in cloud_environments.yml.
//
// To add one: implement Adapter in a new file and register it in its init().
package emails

import (
	"context"
	"regexp"
	"strings"
	"sync"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// Expeditor is the default sender.
var Expeditor = py.Env("EMAIL_EXPEDITOR", "cloud@changeit.com")

// Adapter is an email provider.
type Adapter interface {
	IsDisabled(ctx context.Context) bool
	// Send takes the from, from_name, to, cc, bcc, replyto, subject, content,
	// attachment and attachments keys, and answers {status, adapter, message} or
	// {status: ko, adapter, i18n_code, http_code, error, cid}.
	Send(ctx context.Context, email py.Dict) py.Dict
}

var (
	factories = map[string]func() Adapter{}
	mu        sync.Mutex
	instances = map[string]Adapter{}
)

// Register declares an implementation under the name used in the configuration.
func Register(name string, factory func() Adapter) { factories[name] = factory }

// Default is the configured adapter.
func Default() Adapter { return ByName(config.AdapterType("emails")) }

// ByName is the adapter of that name, the log one when it's unknown.
func ByName(name string) Adapter {
	name = strings.ToLower(name)
	mu.Lock()
	defer mu.Unlock()
	if a, ok := instances[name]; ok {
		return a
	}
	f, ok := factories[name]
	if !ok {
		logger.Errorf(cid.Background(), "[emails] unknown adapter %q: the emails are only logged", name)
		f = factories["log"]
	}
	a := f()
	instances[name] = a
	return a
}

var separators = regexp.MustCompile(`[;,]`)

func normalize(v any) []string {
	var parts []string
	switch t := py.Deref(v).(type) {
	case nil:
	case []any:
		for _, x := range t {
			parts = append(parts, py.Str(x))
		}
	case []string:
		parts = t
	default:
		parts = separators.Split(py.Str(t), -1)
	}
	out, seen := []string{}, map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if k := strings.ToLower(p); p != "" && !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	return out
}

// DedupeRecipients is a copy of the email whose to, cc and bcc are []string without
// any duplicate, an address being kept where it has the highest priority
// (to > cc > bcc): some providers refuse the duplicates. An empty cc or bcc is
// removed.
func DedupeRecipients(email py.Dict) py.Dict {
	c := make(py.Dict, len(email))
	for k, v := range email {
		c[k] = v
	}
	seen := map[string]bool{}
	for _, field := range []string{"to", "cc", "bcc"} {
		kept := []string{}
		for _, a := range normalize(email[field]) {
			if k := strings.ToLower(a); !seen[k] {
				seen[k] = true
				kept = append(kept, a)
			}
		}
		if len(kept) == 0 && field != "to" {
			delete(c, field)
			continue
		}
		c[field] = kept
	}
	return c
}

func init() { Register("log", func() Adapter { return logAdapter{} }) }

// logAdapter only logs the emails.
type logAdapter struct{}

func (logAdapter) IsDisabled(ctx context.Context) bool {
	logger.Infof(ctx, "[Emails][LogAdapter][is_disabled] is_disabled = False")
	return false
}

func (logAdapter) Send(ctx context.Context, email py.Dict) py.Dict {
	logger.Infof(ctx, "[Emails][LogAdapter][send] from = %s, to = %s, subject = %s, message = %s",
		py.Str(py.GetOrElse(email, "from", Expeditor)), py.Str(py.GetOrElse(email, "to", Expeditor)), py.Str(email["subject"]), py.Str(email["content"]))
	return py.Dict{"status": "ok", "adapter": "log", "message": ""}
}
