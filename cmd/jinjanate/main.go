// Command jinjanate renders a jinja2 template like the python tool of the same name
// (jinjanator 25.3.1): the ansible scripts call it. The options which load python code
// (--customize, --filters and --tests) are refused.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/py"
)

const usage = `usage: jinjanate [-h] [-v] [-f {?,ini,json,yaml,env}] [--format-option option]
                 [-e VAR] [--undefined] [--quiet] [-o outfile]
                 template [data]
`

const help = `
Command-line interface to Jinja2 for templating in shell scripts.

positional arguments:
  template              Template file to process
  data                  Input data file name/path; "-" to use stdin

options:
  -h, --help            show this help message and exit
  -v, --version         display version of this program
  -f, --format {?,ini,json,yaml,env}
                        Input data format
  --format-option option
                        Options for data parser
  -e, --import-env VAR  Import environment variables as ` + "`VAR`" + ` variable. Use
                        empty string to import into the global scope
  --undefined           Allow undefined variables to be used in templates
                        (suppress errors)
  --quiet               Suppress informational messages
  -o, --output-file outfile
                        Output to a file instead of stdout
`

const version = "jinjanate 25.3.1, Jinja2 3.1.6"

// exit is an error with the status of the process.
type exit struct {
	code int
	msg  string
}

func (e exit) Error() string { return e.msg }

func misused(format string, a ...any) error {
	return exit{2, usage + "jinjanate: error: " + fmt.Sprintf(format, a...)}
}

type options struct {
	format, output   string
	formatOptions    []string
	importEnv        *string
	undefined, quiet bool
	help, version    bool
	args             []string
}

// names of the options: the value tells whether they take an argument.
var names = map[string]bool{
	"--help": false, "--version": false, "--format": true, "--format-option": true, "--import-env": true, "--undefined": false,
	"--quiet": false, "--output-file": true, "--customize": true, "--filters": true, "--tests": true,
}

var short = map[byte]string{'h': "--help", 'v': "--version", 'f': "--format", 'e': "--import-env", 'o': "--output-file"}

// parse reads the arguments like argparse: -e VAR, -eVAR, --import-env=VAR, and any
// prefix of a long name which isn't ambiguous.
func parse(argv []string) (*options, error) {
	o := &options{format: "?"}
	seen := map[string]bool{}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			o.args = append(o.args, argv[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			o.args = append(o.args, a)
			continue
		}
		name, value, given := "", "", false
		if strings.HasPrefix(a, "--") {
			name, value, given = strings.Cut(a, "=")
			if _, ok := names[name]; !ok {
				var l []string
				for n := range names {
					if strings.HasPrefix(n, name) {
						l = append(l, n)
					}
				}
				if len(l) > 1 {
					slices.Sort(l)
					return nil, misused("ambiguous option: %s could match %s", a, strings.Join(l, ", "))
				}
				if len(l) == 0 {
					return nil, misused("unrecognized arguments: %s", a)
				}
				name = l[0]
			}
		} else {
			name = short[a[1]]
			if name == "" {
				return nil, misused("unrecognized arguments: %s", a)
			}
			if rest := a[2:]; rest != "" {
				if names[name] {
					value, given = strings.TrimPrefix(rest, "="), true
				} else { // -vh is -v -h
					argv = slices.Insert(slices.Clone(argv), i+1, "-"+rest)
				}
			}
		}
		if !names[name] && given {
			return nil, misused("argument %s: ignored explicit argument %s", name, quote(value))
		}
		if names[name] && !given {
			if i++; i >= len(argv) || len(argv[i]) > 1 && argv[i][0] == '-' {
				return nil, misused("argument %s: expected one argument", name)
			}
			value = argv[i]
		}
		if seen[name] && (name == "--format" || name == "--import-env") {
			return nil, misused("%s cannot be specified more than once.", a)
		}
		seen[name] = true
		switch name {
		case "--help":
			o.help = true
			return o, nil
		case "--version":
			o.version = true
			return o, nil
		case "--format":
			if !slices.Contains([]string{"?", "ini", "json", "yaml", "env"}, value) {
				return nil, misused("argument -f/--format: invalid choice: %s (choose from ?, ini, json, yaml, env)", quote(value))
			}
			o.format = value
		case "--format-option":
			o.formatOptions = append(o.formatOptions, value)
		case "--import-env":
			o.importEnv = &value
		case "--undefined":
			o.undefined = true
		case "--quiet":
			o.quiet = true
		case "--output-file":
			o.output = value
		default:
			return nil, exit{1, name + " loads python code: it isn't supported"}
		}
	}
	if len(o.args) == 0 {
		return nil, misused("the following arguments are required: template")
	}
	if len(o.args) > 2 {
		return nil, misused("unrecognized arguments: %s", strings.Join(o.args[2:], " "))
	}
	return o, nil
}

var identifier = regexp.MustCompile(`^[\p{L}\p{Nl}_][\p{L}\p{Nl}\p{Mn}\p{Mc}\p{Nd}\p{Pc}]*$`)

var keywords = strings.Fields(`False None True and as assert async await break class continue def del elif else except
	finally for from global if import in is lambda nonlocal not or pass raise return try while with yield`)

// listName is the variable of a document which is a list. The python tool looks for
// the name of the option in a string: any piece of it is accepted.
func listName(format, option string, given []string) (string, error) {
	name := ""
	for _, g := range given {
		if k, _, _ := strings.Cut(g, "="); option == "" || !strings.Contains(option, k) {
			valid := "this format does not accept any options."
			if option != "" {
				valid = "valid options are '" + strings.Join(strings.Split(option, ""), ", ") + "'"
			}
			return "", exit{2, fmt.Sprintf("Format %s: option '%s' is not valid; %s", format, g, valid)}
		}
	}
	for _, g := range given {
		l := strings.Split(g, "=")
		switch {
		case len(l) != 2:
			return "", exit{4, fmt.Sprintf("Format %s: option '%s' value '' contains more than one '='.", format, g)}
		case !identifier.MatchString(l[1]):
			return "", exit{4, fmt.Sprintf("Format %s: option '%s' value '%s' is not a valid Python identifier.", format, l[0], l[1])}
		case slices.Contains(keywords, l[1]):
			return "", exit{4, fmt.Sprintf("Format %s: option '%s' value '%s' is a Python keyword.", format, l[0], l[1])}
		}
		name = l[1]
	}
	return name, nil
}

func quote(v any) string { return "'" + py.Str(v) + "'" }

func environ() py.Obj {
	o := py.Obj{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		o = append(o, py.KV{K: k, V: v})
	}
	return o
}

// variables are the context of the template.
func (o *options) variables() (py.Obj, error) {
	data := ""
	if len(o.args) > 1 {
		data = o.args[1]
	}
	if o.format == "?" {
		suffix := filepath.Ext(filepath.Base(data))
		switch {
		case data == "" || data == "-":
			o.format = "env"
		case suffix == ".ini" || suffix == ".json" || suffix == ".yaml" || suffix == ".env":
			o.format = suffix[1:]
		case suffix == ".yml":
			o.format = "yaml"
		default:
			return nil, exit{1, fmt.Sprintf("No format which can read '%s' files available", suffix)}
		}
	}
	var in []byte
	var err error
	fromEnv := o.format == "env" && data == ""
	switch {
	case fromEnv:
	case data == "" || data == "-":
		in, err = io.ReadAll(os.Stdin)
	default:
		in, err = os.ReadFile(data) // #nosec G703 -- the file is given on the command line
	}
	if err != nil {
		return nil, err
	}
	option := map[string]string{"json": "array-name", "yaml": "sequence-name"}[o.format]
	name, err := listName(o.format, option, o.formatOptions)
	if err != nil {
		return nil, err
	}
	if fromEnv {
		return environ(), nil
	}
	vars, err := read(o.format, option, name, strings.ReplaceAll(string(in), "\r\n", "\n"))
	if err != nil || o.importEnv == nil {
		return vars, err
	}
	if *o.importEnv == "" {
		return append(vars, environ()...), nil
	}
	return append(vars, py.KV{K: *o.importEnv, V: environ()}), nil
}

func run(argv []string, stdout, stderr io.Writer) error {
	o, err := parse(argv)
	if err != nil {
		return err
	}
	if o.help {
		_, err := io.WriteString(stdout, usage+help)
		return err
	}
	if o.version {
		_, err := fmt.Fprintln(stdout, version)
		return err
	}
	if !o.quiet {
		fmt.Fprintln(stderr, version)
	}
	vars, err := o.variables()
	if err != nil {
		return err
	}
	load := func(name string) (string, error) {
		b, err := os.ReadFile(name) // #nosec G304 -- the file is given on the command line
		return strings.ReplaceAll(string(b), "\r\n", "\n"), err
	}
	src, err := load(o.args[0])
	if err != nil {
		return err
	}
	env := func(args ...any) (any, error) {
		if len(args) == 0 {
			return nil, errors.New("env: the name of the variable is required")
		}
		if v, ok := os.LookupEnv(py.Str(args[0])); ok {
			return v, nil
		}
		if len(args) > 1 && args[1] != nil {
			return args[1], nil
		}
		return nil, fmt.Errorf("KeyError: %s", quote(args[0]))
	}
	out, err := jinja.RenderOrdered(src, vars, jinja.Options{
		KeepTrailingNewline: true, StrictUndefined: !o.undefined, Extensions: true, Loader: load,
		Filters: map[string]func(args ...any) (any, error){"env": env}, Globals: map[string]any{"env": env},
	})
	if err != nil {
		return err
	}
	if o.output != "" {
		return os.WriteFile(o.output, []byte(out), 0o600)
	}
	_, err = io.WriteString(stdout, out)
	return err
}

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, err)
	var e exit
	if errors.As(err, &e) {
		os.Exit(e.code)
	}
	os.Exit(1)
}
