package mail

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"cwcloud-api/internal/py"
)

// The expected values come from the former Python implementation: the decisions of the
// spam filter and the renderings must stay the same.
func TestParityWithPython(t *testing.T) {
	checkCorpus(t, py.Env("MAIL_CORPUS", "testdata/corpus.json"))
	// the empty, very short or special values
	checkCorpus(t, "testdata/edges.json")
}

func checkCorpus(t *testing.T, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Spam []struct {
			In   string
			OK   bool
			Code string
			Lang string
			P    float64
		}
		Markdown []struct{ In, Out string }
		HTML     []struct{ In, Out, Mail string }
	}
	if err := json.Unmarshal(b, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, c := range corpus.Spam {
		// the only difference wanted: Python refused the short sentences of an unsure language
		if !c.OK && c.P < sureLanguageProbability && (c.Code == "lang_not_allowed" || c.Code == "low_confidence_lang") && shortSentence(py.Strip(c.In)) {
			c.OK, c.Code = true, "message_acceptable"
		}
		if ok, code := CheckMessage(c.In); ok != c.OK || code != c.Code {
			t.Errorf("CheckMessage(%q) = %v %s, want %v %s", c.In, ok, code, c.OK, c.Code)
		}
		lang, p, err := detectLanguage(py.Strip(c.In))
		if err != nil || lang != c.Lang || math.Abs(p-c.P) > 1e-6 {
			t.Errorf("detectLanguage(%q) = %s %v (%v), want %s %v", c.In, lang, p, err, c.Lang, c.P)
		}
	}
	for _, c := range corpus.Markdown {
		if got := MarkdownToHTML(c.In); got != c.Out {
			t.Errorf("MarkdownToHTML(%q)\n got %q\nwant %q", c.In, got, c.Out)
		}
	}
	for _, c := range corpus.HTML {
		if got := ToMarkdown(c.In); got != c.Out {
			t.Errorf("ToMarkdown(%q)\n got %q\nwant %q", c.In, got, c.Out)
		}
		if got := MessageHTML(c.In); got != c.Mail {
			t.Errorf("MessageHTML(%q)\n got %q\nwant %q", c.In, got, c.Mail)
		}
	}
}

func TestUsageParityWithPython(t *testing.T) {
	b, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := py.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	corpus := py.AsDict(v)
	for _, c := range py.AsList(corpus["recipients"]) {
		if email, want := py.AsDict(py.AsList(c)[0]), py.AsList(c)[1]; int64(countRecipients(email)) != want {
			t.Errorf("countRecipients(%v) = %d, want %v", email, countRecipients(email), want)
		}
	}
	for _, c := range py.AsList(corpus["sent"]) {
		if result, want := py.AsDict(py.AsList(c)[0]), py.AsList(c)[1]; IsSent(result) != want {
			t.Errorf("IsSent(%v) = %v, want %v", result, IsSent(result), want)
		}
	}
}
