package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	t.Setenv("user", "env")
	dir := t.TempDir()
	for name, content := range map[string]string{
		"t.j2": "{{ user }}{% for k, v in (d or {}).items() %} {{ k }}={{ v }}{% endfor %}\n", "v.j2": "{{ V.user }} {{ user }}", "l.j2": "{{ l }}",
		"d.json": `{"user": "json", "d": {"z": 1.50, "a": true}}`, "d.yaml": "user: yaml\nd: {z: 010, a: yes}\n", "l.json": "[1]",
		"d.env": "user=dot # comment\nd=\n", "d.ini": "[user]\nA = 1\n[d]\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	for _, c := range []struct {
		args, want string
		code       int
	}{
		{"--undefined t.j2", "env\n", 0},
		{"t.j2", "", 1},
		{"t.j2 d.json", "json z=1.5 a=True\n", 0},
		{"-e= t.j2 d.json", "env z=1.5 a=True\n", 0},
		{"--import-env V v.j2 d.yaml", "env yaml", 0},
		{"t.j2 d.yaml", "yaml z=8 a=True\n", 0},
		{"t.j2 d.env", "dot\n", 0},
		{"t.j2 d.ini", "{'a': '1'}\n", 0},
		{"l.j2 l.json", "", 3},
		{"--format-option array-name=l l.j2 l.json", "[1]", 0},
		{"--format-option array-name=if l.j2 l.json", "", 4},
		{"--format-option nope=l l.j2 l.json", "", 2},
		{"-f json -f json t.j2", "", 2},
		{"", "", 2},
	} {
		var out strings.Builder
		err := run(strings.Fields(c.args), &out, io.Discard)
		code := 0
		var e exit
		if errors.As(err, &e) {
			code = e.code
		} else if err != nil {
			code = 1
		}
		if out.String() != c.want || code != c.code {
			t.Errorf("%s: %q, status %d (%v)", c.args, out.String(), code, err)
		}
	}
}
