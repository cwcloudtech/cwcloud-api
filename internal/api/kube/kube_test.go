package kube

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/k8s"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{
		`{`:          "Expecting property name enclosed in double quotes: line 1 column 2 (char 1)",
		"{\n\"a\":}": "Expecting value: line 2 column 5 (char 6)",
		``:           "Expecting value: line 1 column 1 (char 0)",
		`[]`:         "'list' object has no attribute 'get'",
		`null`:       "'NoneType' object has no attribute 'get'",
		`"é"`:        "'str' object has no attribute 'get'",
		`1.5`:        "'float' object has no attribute 'get'",
		`{"a": 1}`:   "",
	} {
		_, err := parse(message{data: []byte(in)})
		if got := ""; err != nil {
			got = err.Error()
			if got != want {
				t.Errorf("%q: %q instead of %q", in, got, want)
			}
		} else if want != "" {
			t.Errorf("%q is accepted", in)
		}
	}
}

func TestPyText(t *testing.T) {
	for in, want := range map[string]string{
		`{"a": [1, null, true], "b": "x"}`: "{'a': [1, None, True], 'b': 'x'}",
		`false`:                            "False", `1.0`: "1.0", `"x"`: "x", `[]`: "[]",
	} {
		v, err := py.DecodeOrdered([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if got := pyText(v); got != want {
			t.Errorf("%s: %s instead of %s", in, got, want)
		}
	}
}

func TestTimestamp(t *testing.T) {
	for in, want := range map[any]any{
		"2024-01-02T03:04:05Z":           "2024-01-02T03:04:05.000000",
		"2024-01-02T03:04:05.123456789Z": "2024-01-02T03:04:05.123456",
		nil:                              nil, "": nil,
	} {
		if got := timestamp(in); got != want {
			t.Errorf("%v: %v instead of %v", in, got, want)
		}
	}
}

// The websocket opens under the recorder of the access log, with the protocol asked by
// the client, and the messages wait for the client before the end.
func TestSession(t *testing.T) {
	srv := httptest.NewServer(web.Observe(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrade(w, r, "bearer")
		if err != nil {
			t.Error(err)
			return
		}
		s := newSession(r.Context(), conn)
		defer s.close()
		m := <-s.incoming
		s.output(string(m.data) + "é")
	})))
	defer srv.Close()
	conn, _, err := (&websocket.Dialer{Subprotocols: []string{"bearer", "token"}}).Dial("ws"+strings.TrimPrefix(srv.URL, "http"), http.Header{"Origin": {"https://elsewhere"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if conn.Subprotocol() != "bearer" {
		t.Errorf("protocol %q", conn.Subprotocol())
	}
	_ = conn.WriteMessage(websocket.TextMessage, []byte("hi"))
	if _, b, err := conn.ReadMessage(); err != nil || string(b) != `{"type": "output", "data": "hi\u00e9"}` {
		t.Errorf("%s %v", b, err)
	}
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Errorf("closed with %v", err)
	}
}

func TestTemplateValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `{"id": 12}`
		if strings.Contains(r.URL.Path, "/repository/files/") {
			body = `{"content": "bmFtZTogeA=="}`
			if !strings.HasSuffix(r.URL.Path, "/objects-management-values/secret.yaml") || r.URL.Query().Get("ref") != "main" {
				t.Errorf("asked for %s", r.RequestURI)
			}
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	gitlab.HelmChartsRepoURL, gitlab.HelmChartsRepoID, gitlab.Token = srv.URL+"/group/charts.git", "12", "tk"
	c := web.NewCtx(nil, httptest.NewRequest(http.MethodGet, "/", nil))
	c.Params["kind"] = "secret"
	if r := getTemplateValues(c); r.Status != http.StatusOK || string(r.Data) != "name: x" {
		t.Errorf("%d %s", r.Status, r.Data)
	}
}

func TestReadCharts(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"charts/redis/Chart.yaml":          "name: redis",
		"charts/redis/templates/a.yaml":    "a: 1",
		"charts/pg/external-chart.yaml":    "name: pg\nversion: \"1.10\"\nrepository: https://r",
		"charts/pg/README.md":              "left out",
		"charts/pg/templates/ignored.yaml": "b: 2",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "charts/redis/link.yaml")
	if err := os.Symlink("Chart.yaml", link); err != nil {
		t.Fatal(err)
	}
	selected := []any{"redis", "pg"}
	files, charts, external, err := readCharts(root, selected, nil)
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{}
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	// like python, only the directory of external-chart.yaml itself is left out
	if want := []string{"/charts/pg/templates/ignored.yaml", "/charts/redis/Chart.yaml", "/charts/redis/link.yaml", "/charts/redis/templates/a.yaml"}; !reflect.DeepEqual(paths, want) {
		t.Errorf("files %v", paths)
	}
	if !reflect.DeepEqual(charts, []any{"redis"}) || len(external) != 1 || k8s.Str(external[0], "version") != "1.10" || len(selected) != 2 {
		t.Errorf("charts %v, external %v", charts, external)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := errors.Join(os.WriteFile(secret, []byte("s"), 0o600), os.Remove(link), os.Symlink(secret, link)); err != nil {
		t.Fatal(err)
	}
	if files, _, _, err := readCharts(root, selected, nil); err == nil {
		t.Errorf("a link gives a file of the server: %v", files)
	}
}
