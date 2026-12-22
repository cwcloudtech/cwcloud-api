package tracker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"cwcloud-api/internal/py"
)

// The expected values come from the former Python implementation.
func TestLocateParity(t *testing.T) {
	b, err := os.ReadFile("testdata/locations.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		IPAPI, IPInfo []any
		Out           py.Dict
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	var answers map[string][]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := answers[strings.TrimSuffix(r.URL.Path, "/8.8.4.4/json")]
		w.WriteHeader(int(a[0].(float64)))
		_ = json.NewEncoder(w).Encode(a[1])
	}))
	defer srv.Close()
	defer func(a, b string) { ipapiURL, ipinfoURL = a, b }(ipapiURL, ipinfoURL)
	ipapiURL, ipinfoURL = srv.URL+"/ipapi", srv.URL+"/ipinfo"
	for i, c := range cases {
		answers = map[string][]any{"/ipapi": c.IPAPI, "/ipinfo": c.IPInfo}
		got, _ := json.Marshal(Locate(context.Background(), "8.8.4.4"))
		if want, _ := json.Marshal(c.Out); string(got) != string(want) {
			t.Errorf("case %d\n got %s\nwant %s", i, got, want)
		}
	}
}
