package jinja

import (
	"encoding/json"
	"os"
	"testing"

	"cwcloud-api/internal/py"
	"cwcloud-api/internal/templates"
)

// The cases were rendered by the jinja2 of python: "out" is its output, "err" the class
// of its exception.
func TestParity(t *testing.T) {
	data, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Vars  map[string]json.RawMessage
		Cases []struct {
			Src, File, Vars, Opts, Out, Err string
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, c := range doc.Cases {
		v, err := py.DecodeOrdered(doc.Vars[c.Vars])
		if err != nil {
			t.Fatal(err)
		}
		if c.File != "" {
			if c.Src, err = templates.Read(c.File); err != nil {
				t.Fatal(err)
			}
		}
		var o Options
		for _, f := range c.Opts {
			switch f {
			case 'a':
				o.Autoescape = true
			case 't':
				o.TrimBlocks = true
			case 'l':
				o.LstripBlocks = true
			case 'k':
				o.KeepTrailingNewline = true
			case 's':
				o.StrictUndefined = true
			case 'x':
				o.Extensions = true
			}
		}
		o.Loader = func(name string) (string, error) {
			if s, ok := pages[name]; ok {
				return s, nil
			}
			return "", os.ErrNotExist
		}
		out, err := RenderOrdered(c.Src, v.(py.Obj), o)
		class := ""
		if err != nil {
			class = err.(*Error).Class
		}
		if out != c.Out || class != c.Err {
			t.Errorf("%q %s (%s)\n got %q %s %v\nwant %q %s", c.Src, c.File, c.Opts, out, class, err, c.Out, c.Err)
		}
	}
}

// pages are the templates which the cases include, import or extend.
var pages = map[string]string{
	"base":  "<{% block a %}A{{ x }}{% endblock %}|{% block b %}B{% endblock %}>",
	"mid":   "{% extends 'base' %}{% block a %}[{{ super() }}]{% endblock %}",
	"inc":   "inc:{{ x }}{{ y }}{% set z = 3 %}",
	"tools": "{% macro hi(n, g='hello') %}{{ g }} {{ n }}{{ x }}{% endmacro %}{% set v = 42 %}{% set _p = 1 %}",
}
