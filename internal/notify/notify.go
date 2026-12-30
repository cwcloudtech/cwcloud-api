// Package notify posts the notices of the platform to Slack and Discord, with the
// Slack attachments format both understand.
//
// The notices are sent in the background, in order, by a single worker: neither a
// slow webhook nor a flood of errors can hold a request back.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"cwcloud-api/internal/py"
)

const (
	slackWebhook   = "https://hooks.slack.com/services/%s"
	discordWebhook = "https://discord.com/api/webhooks/%s/slack"
	// maxLen is the length limit of a Discord message.
	maxLen  = 2000
	maxWait = 1000
)

// Notifier is a destination of the notices.
type Notifier interface {
	Name() string
	// Notify posts the notice. A public one also goes to the public channel.
	Notify(ctx context.Context, n Notice) error
}

// Notice is a message with its level.
type Notice struct {
	Level  string
	Color  string
	Text   string
	Public bool
}

// webhook is a Slack compatible incoming webhook.
type webhook struct {
	name, url          string
	token, publicToken string
	username           string
	channel, icon      string
	escape             *strings.Replacer // nil for Discord, which shows the text as it is
	client             *http.Client
}

// slackEscape keeps the text of a user from being read as a mention or a link:
// "<!channel>" would ping everyone.
var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Slack is the notifier configured by SLACK_TOKEN and SLACK_TOKEN_PUBLIC.
func Slack() Notifier {
	return &webhook{
		name: "slack", url: slackWebhook, token: os.Getenv("SLACK_TOKEN"), publicToken: os.Getenv("SLACK_TOKEN_PUBLIC"),
		username: username(), channel: py.Env("SLACK_CHANNEL", "#cloud"), icon: py.Env("SLACK_EMOJI", ":cwcloud:"), client: client(),
		escape: slackEscape,
	}
}

// Discord is the notifier configured by DISCORD_TOKEN and DISCORD_TOKEN_PUBLIC.
func Discord() Notifier {
	return &webhook{
		name: "discord", url: discordWebhook, token: os.Getenv("DISCORD_TOKEN"), publicToken: os.Getenv("DISCORD_TOKEN_PUBLIC"),
		username: username(), client: client(),
	}
}

func client() *http.Client {
	return &http.Client{Timeout: time.Duration(py.EnvInt("TIMEOUT", 60)) * time.Second}
}

func username() string {
	for _, u := range []string{py.Env("SLACK_USERNAME", "cwcloud"), os.Getenv("DISCORD_USERNAME")} {
		if py.IsEnabled(u) {
			return u
		}
	}
	return "logger"
}

func (w *webhook) Name() string { return w.name }

func (w *webhook) Notify(ctx context.Context, n Notice) error {
	tokens := []string{w.token}
	if n.Public && py.IsEnabled(w.publicToken) {
		tokens = append(tokens, w.publicToken)
	}
	var failed error
	for _, t := range tokens {
		if py.IsDisabled(t) {
			continue
		}
		if err := w.post(ctx, t, n); err != nil {
			failed = err
		}
	}
	return failed
}

func (w *webhook) post(ctx context.Context, token string, n Notice) error {
	text := n.Text
	if r := []rune(text); len(r) > maxLen {
		text = string(r[:maxLen-1]) + "…"
	}
	title, body := split(n.Level, text)
	if w.escape != nil {
		title, body = w.escape.Replace(title), w.escape.Replace(body)
	}
	data := map[string]any{
		"attachments": []map[string]any{{"color": n.Color, "text": body, "title": title}},
		"username":    w.username,
	}
	if w.channel != "" {
		data["channel"], data["icon_emoji"] = w.channel, w.icon
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf(w.url, token), bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("%s: invalid webhook", w.name)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		// the error of the client holds the URL, hence the token
		return fmt.Errorf("%s: the webhook can't be reached", w.name)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: the webhook answered %d", w.name, resp.StatusCode)
	}
	return nil
}

// split turns "[TAG] :emoji: text" into a "TAG :emoji:" title and its text, like
// the notices of the other comwork applications. Any other text is under its level.
func split(level, text string) (title, body string) {
	s := strings.TrimSpace(text)
	end := strings.IndexByte(s, ']')
	if !strings.HasPrefix(s, "[") || end < 0 {
		return level, text
	}
	tag, rest := s[1:end], strings.TrimSpace(s[end+1:])
	if !strings.HasPrefix(rest, ":") {
		return level, text
	}
	i := strings.IndexByte(rest[1:], ':')
	if i < 0 {
		return level, text
	}
	return tag + " " + rest[:i+2], strings.TrimSpace(rest[i+2:])
}

type dispatcher struct {
	once      sync.Once
	notifiers []Notifier
	queue     chan Notice
	pending   sync.WaitGroup
	onError   func(error)
}

var std dispatcher

// OnError is told about the notices which could not be posted.
func OnError(fn func(error)) { std.onError = fn }

// Send queues the notice for every configured notifier. It never blocks: when too
// many notices are waiting, it's dropped.
func Send(n Notice) {
	std.once.Do(func() {
		std.notifiers = []Notifier{Slack(), Discord()}
		std.queue = make(chan Notice, maxWait)
		go std.run()
	})
	std.pending.Add(1)
	select {
	case std.queue <- n:
	default:
		std.pending.Done()
	}
}

func (d *dispatcher) run() {
	for n := range d.queue {
		for _, t := range d.notifiers {
			if err := t.Notify(context.Background(), n); err != nil && d.onError != nil {
				d.onError(err)
			}
		}
		d.pending.Done()
	}
}

// Flush waits for the queued notices, at most for the given time.
func Flush(timeout time.Duration) {
	done := make(chan struct{})
	go func() { std.pending.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}
