package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The addresses tried by the bots neither break the metrics page nor add a series each, even
// when the answer is the redirection of an extra slash.
func TestMetricsSurviveBots(t *testing.T) {
	r := NewRouter()
	r.mux.Get("/items/{id}", func(w http.ResponseWriter, req *http.Request) { setRoute(req, "/items/{id}") })
	h := Observe(r)
	call := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	call("GET", "/%c0")
	call("GET", "/items/%c0")
	if w := call("GET", "/items/tried%c0/"); w.Code != http.StatusTemporaryRedirect {
		t.Fatalf("an extra slash = %d", w.Code)
	}
	call("GET", "/items/tried-1/")
	call("GET", "/wp-config.php")
	call("BREW", "/items/1")
	w := call("GET", "/metrics")
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d: %s", w.Code, body)
	}
	for _, want := range []string{`handler="/items/{id}"`, `handler="none"`} {
		if !strings.Contains(body, want) {
			t.Errorf("%s is missing", want)
		}
	}
	for _, no := range []string{"tried", "wp-config", "BREW"} {
		if strings.Contains(body, no) {
			t.Errorf("%q must not be a label", no)
		}
	}
}
