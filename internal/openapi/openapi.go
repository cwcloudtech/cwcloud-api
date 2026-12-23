// Package openapi holds the contract of the API, openapi.json. It's the single
// source of the documentation (served at the root) and of the validation of the
// requests (internal/web): a new endpoint, parameter or field starts there.
//
// Besides the standard keywords, the fields may have:
//   - x-default-env: the environment variable overriding a default number;
//   - x-split: a "a@b.c; d@e.f" string is accepted for a list;
//   - x-raw-body (operation): the handler reads the body itself.
package openapi

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"strings"
	"sync"

	"cwcloud-api/internal/config"
)

//go:embed openapi.json
var document []byte

// Favicon is the icon of the documentation pages, the one of www.cwcloud.tech.
//
//go:embed favicon.ico
var Favicon []byte

// Title is the name of the API.
const Title = "Comwork Cloud API"

// Defaults are the default values which depend on the configuration, by the one written in
// openapi.json. They're set before the document is first read.
var Defaults = map[string]func() any{}

// Document is openapi.json for the running version and API prefix.
var Document = sync.OnceValue(func() []byte {
	version, _ := json.Marshal(config.AppVersion)
	d := bytes.Replace(document, []byte(`"{version}"`), version, 1)
	if config.APIVersion != "v1" {
		d = bytes.ReplaceAll(d, []byte("\n    \"/v1/"), []byte("\n    \"/"+config.APIVersion+"/"))
	}
	for static, value := range Defaults {
		if v, _ := value().(string); v != "" {
			written, _ := json.Marshal(v)
			d = bytes.ReplaceAll(d, []byte(`"default": "`+static+`"`), append([]byte(`"default": `), written...))
		}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, d); err != nil {
		panic(err)
	}
	return compact.Bytes()
})

const swagger = `
    <!DOCTYPE html>
    <html>
    <head>
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <link type="text/css" rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui.css">
    <link rel="shortcut icon" href="/favicon.ico">
    <title>{title} - Swagger UI</title>
    <style>
    /* Swagger UI limits every field to 175px on a narrow window. */
    .swagger-ui .filter .operation-filter-input { max-width: none }
    </style>
    </head>
    <body>
    <div id="swagger-ui">
    </div>
    <script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
    <script>
    // Keeps the endpoints whose section, method, path or summary has every word, whatever
    // the case. A word of one or two letters is only looked for at the beginning of the
    // others: "ai" finds the AI section, not the emails.
    const opsFilter = (sections, phrase) => {
        const words = phrase.toLowerCase().split(/\s+/).filter(Boolean)
        const has = (text, word) => word.length > 2
            ? text.includes(word)
            : text.split(/[^\p{L}\p{N}]+/u).some((w) => w.startsWith(word))
        return sections
            .map((section, name) => section.update("operations", (operations) => operations.filter((o) => {
                const text = [name, o.get("method"), o.get("path"), o.getIn(["operation", "summary"])].join(" ").toLowerCase()
                return words.every((word) => has(text, word))
            })))
            .filter((section) => section.get("operations").size > 0)
    }
    const ui = SwaggerUIBundle({
        url: '/openapi.json',
        dom_id: "#swagger-ui",
        layout: "BaseLayout",
        deepLinking: true,
        showExtensions: true,
        showCommonExtensions: true,
        persistAuthorization: true,
        filter: true,
        plugins: [{ fn: { opsFilter } }],
        onComplete: () => {
            const search = document.querySelector(".operation-filter-input")
            if (search) search.placeholder = "Filter by section or endpoint"
        },
        presets: [SwaggerUIBundle.presets.apis, SwaggerUIBundle.SwaggerUIStandalonePreset],
    })
    </script>
    </body>
    </html>
    `

const redoc = `
    <!DOCTYPE html>
    <html>
    <head>
    <title>{title} - ReDoc</title>
    <meta charset="utf-8"/>
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <link rel="shortcut icon" href="/favicon.ico">
    <style>
      body {
        margin: 0;
        padding: 0;
      }
    </style>
    </head>
    <body>
    <noscript>
        ReDoc requires Javascript to function. Please enable it to browse the documentation.
    </noscript>
    <redoc spec-url="/openapi.json"></redoc>
    <script src="https://cdn.jsdelivr.net/npm/redoc@2/bundles/redoc.standalone.js"> </script>
    </body>
    </html>
    `

// Swagger is the interactive documentation.
func Swagger() string { return strings.ReplaceAll(swagger, "{title}", Title) }

// Redoc is the other documentation page.
func Redoc() string { return strings.ReplaceAll(redoc, "{title}", Title) }
