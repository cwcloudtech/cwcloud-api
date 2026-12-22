// Package jinja renders jinja2 templates: those of the application, and the ones the
// administrators store in the database (environments, playbooks, charts). It's an
// interpreter of the jinja2 3.1 language with the python semantics of its values,
// because the templates of the users rely on both.
package jinja

import (
	"fmt"
	"strings"

	"cwcloud-api/internal/py"
	"cwcloud-api/internal/templates"
)

// Options are those of the jinja2 Environment. The python code enables the autoescape
// for the .html and .xml files only, thus not for the .j2 ones; but a source given
// by Environment(autoescape=select_autoescape(...)).from_string is escaped.
type Options struct {
	Autoescape          bool
	TrimBlocks          bool
	LstripBlocks        bool
	KeepTrailingNewline bool
	StrictUndefined     bool

	// Extensions enables the tags do, break and continue.
	Extensions bool
	// Loader reads the templates which are included, imported or extended.
	Loader func(name string) (string, error)
	// Filters and Globals are added to those of jinja2. A keyword argument is given
	// after the others.
	Filters map[string]func(args ...any) (any, error)
	Globals map[string]any
}

// Render renders the source with the variables, like jinja2.Template(src).render(vars).
// The error is an *Error.
func Render(src string, vars py.Dict, opts ...Options) (string, error) {
	return render(src, vars, opts)
}

// RenderOrdered is Render for the variables whose keys have to keep their order.
func RenderOrdered(src string, vars py.Obj, opts ...Options) (string, error) {
	return render(src, vars, opts)
}

func render(src string, vars any, opts []Options) (out string, err error) {
	defer func() {
		if e := recover(); e != nil {
			out = ""
			if je, ok := e.(*Error); ok {
				err = je
			} else {
				err = &Error{"Exception", fmt.Sprint(e)}
			}
		}
	}()
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	t := parse(src, o)
	r := &run{o: o, globals: &scope{vars: map[string]any{}}}
	for k, v := range globals {
		r.globals.vars[k] = v
	}
	for k, v := range o.Globals {
		r.globals.vars[k] = fromGo(v)
	}
	ctx := r.globals.child()
	if d, ok := fromGo(vars).(*dict); ok {
		for _, e := range d.o {
			ctx.vars[str(e.k)] = e.v
		}
	}
	var b strings.Builder
	r.render(t, ctx.child(), &b)
	return b.String(), nil
}

// RenderFile renders a template of the application (internal/templates).
func RenderFile(name string, vars py.Dict, opts ...Options) (string, error) {
	src, err := templates.Read(name)
	if err != nil {
		return "", err
	}
	return Render(src, vars, opts...)
}
