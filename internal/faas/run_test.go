package faas

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"cwcloud-api/internal/py"
)

// The arguments come from anonymous callers: whatever they are, each language has to read
// the same value back, without evaluating anything.
func TestLiteral(t *testing.T) {
	values := []string{
		"plain", "", "héllo \U0001F600", `a"b\c`, "two\nlines\ttab\r", "$HOME ${HOME} $(id) `id`", `\`, `\"`, `"); evil(); ("`,
		"{{ env }} {% raw %} ${x}", "a\u2028b\x01\x7f", `{"a":"x\ny","b":[1.0,null]}`,
	}
	programs := map[string]func(l string) *exec.Cmd{
		"python":     func(l string) *exec.Cmd { return exec.Command("python3", "-c", "import sys\nsys.stdout.write("+l+")") },
		"javascript": func(l string) *exec.Cmd { return exec.Command("node", "-e", "process.stdout.write("+l+")") },
		"bash":       func(l string) *exec.Cmd { return exec.Command("bash", "-c", "printf %s "+l) },
	}
	for _, v := range values {
		if got, err := strconv.Unquote(literal("go", v)); err != nil || got != v {
			t.Errorf("go: %q gives %q, %v", v, got, err)
		}
		for language, program := range programs {
			cmd := program(literal(language, v))
			if cmd.Err != nil {
				continue // not installed
			}
			cmd.Env = append(cmd.Environ(), "PYTHONIOENCODING=UTF-8", "PYTHONUTF8=1")
			if out, err := cmd.Output(); err != nil || string(out) != v {
				t.Errorf("%s: %q gives %q, %v", language, v, out, err)
			}
		}
	}
}

// The code of a function is a template, but the values of its arguments aren't.
func TestSource(t *testing.T) {
	env := py.Dict{"KEY": "a&b"}
	src, err := Source("bash", "handle() { echo \"{{ env['KEY'] }} {{ user_auth_key }} $1\"; }", []string{"{{ env['KEY'] }}", `{ "a" : 1 }`}, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `#!/usr/bin/env bash

handle() { echo "a&amp;b x-unauthenticated $1"; }

r=$(handle "{{ env['KEY'] }}" "{\"a\":1}")
echo "${r}"`
	if src != want {
		t.Errorf("got\n%s\nwant\n%s", src, want)
	}
}

// The programs were rendered by jinja2. Only the include of utils.py was added to the
// python ones, instead of the definition of cwcloud_parse_response.
func TestSourceParity(t *testing.T) {
	b, err := os.ReadFile("testdata/programs.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Language, Code string
		Args           []string
		Env, Auth      py.Dict
		Want           string
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got, err := Source(c.Language, c.Code, c.Args, c.Env, c.Auth); err != nil || got != c.Want {
			t.Errorf("%s %q: %v, got\n%q\nwant\n%q", c.Language, c.Code, err, got, c.Want)
		}
	}
}
