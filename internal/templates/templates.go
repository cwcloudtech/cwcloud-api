// Package templates embeds the templates of the application: the .j2 ones are jinja2
// templates, the .tmpl ones are Go templates.
package templates

import (
	"embed"
	"io/fs"
)

//go:embed all:files
var files embed.FS

// FS gives the templates, under files/.
var FS fs.FS = files

// Read is the source of a template: "email.j2", "faas/handle/handle.py.j2"...
func Read(name string) (string, error) {
	b, err := files.ReadFile("files/" + name)
	return string(b), err
}
