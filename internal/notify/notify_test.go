package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

// The text of a user can't ping the channel of Slack, and Discord shows it as it is.
func TestTheTextIsEscapedForSlackOnly(t *testing.T) {
	t.Setenv("SLACK_TOKEN", "T/B/c")
	t.Setenv("DISCORD_TOKEN", "1/a")
	for n, want := range map[Notifier]string{Slack(): "&lt;!channel&gt; &amp; co", Discord(): "<!channel> & co"} {
		var got string
		n.(*webhook).client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			var p struct{ Attachments []struct{ Text string } }
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				return nil, err
			}
			got = p.Attachments[0].Text
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		})
		if err := n.Notify(t.Context(), Notice{Level: "INFO", Text: "[CONTACT] :email: <!channel> & co"}); err != nil || got != want {
			t.Errorf("%s: got %q (%v), want %q", n.Name(), got, err, want)
		}
	}
}
