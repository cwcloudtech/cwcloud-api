package faas

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"github.com/dlclark/regexp2"
	"github.com/google/uuid"

	"cwcloud-api/internal/adapters/pubsub"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/templates"
	"cwcloud-api/internal/util"
)

// functionsDir is where the source of a function is written for the time of its run.
const functionsDir = "/functions"

// programs are the templates of the program of each language, around the function.
var programs = template.Must(template.ParseFS(templates.FS, "files/faas/main/*.tmpl"))

var runCounter = obs.NewCounter("consumer", "consumer counter")

// Consume runs the function of an invocation received from the broker.
func Consume(ctx context.Context, msg pubsub.Message) {
	// the stop of the consumer doesn't interrupt the function which is running
	ctx = context.WithoutCancel(ctx)
	ctx, span := obs.Span(ctx, "faas-consumer", "asyncworker", "")
	defer span.End()
	runCounter.Inc(ctx, "asyncworker", "")

	decoded, err := pubsub.Default().Decode(msg)
	if err != nil {
		logger.Errorf(ctx, "[consume][handle] the message can't be decoded: %v", err)
		return
	}
	payload := py.AsDict(decoded)
	if payload == nil {
		logger.Debugf(ctx, "[consume][handle] payload is none")
		return
	}
	logger.Debugf(ctx, "[consume][handle] receive : %s", redacted(payload))
	// the id is also the name of a file
	id := py.AsStr(payload["id"])
	if !py.IsUUID(id) {
		logger.Errorf(ctx, "[consume][handle] the payload is not valid, missing invocation id")
		return
	}
	defer func() {
		if err := pubsub.Default().Reply(ctx, msg, payload); err != nil {
			logger.Errorf(ctx, "[consume][handle] the message can't be acknowledged: %v", err)
		}
	}()

	content := py.AsDict(payload["content"])
	if content == nil {
		content = py.Dict{}
		payload["content"] = content
	}
	result, err := run(ctx, id, content)
	content["state"] = Complete
	if err != nil {
		logger.Errorf(ctx, "[consumer][error_invocation] %v, payload = %s", err, redacted(payload))
		content["state"], result = Failed, err.Error()
	}
	content["result"] = result
	logger.Debugf(ctx, "[consume][update_invocation] update invocation with : %s, invocation_url = %s/v1/faas/invocation/%s", redacted(payload), APIURL, id)
	code, body, err := callAPI(ctx, http.MethodPut, "/v1/faas/invocation/"+id, payload)
	if err != nil {
		logger.Errorf(ctx, "[consume][update_invocation] the API can't be reached: %v", err)
	} else if code != http.StatusOK {
		logger.Errorf(ctx, "[consume][update_invocation] bad response from the API: code = %d, body = %s", code, body)
	}
}

// redacted is the payload for the logs, without the credential of the caller.
func redacted(payload py.Dict) string {
	content := py.Dict{}
	for k, v := range py.AsDict(payload["content"]) {
		if k == "user_auth" {
			v = "***"
		}
		content[k] = v
	}
	p := py.Dict{}
	for k, v := range payload {
		p[k] = v
	}
	p["content"] = content
	return py.Str(p)
}

// run gives the output of the function. An error is the result shown to the user; the
// failure of the function itself isn't one: its output is empty.
func run(ctx context.Context, id string, content py.Dict) (string, error) {
	fid := py.AsStr(content["function_id"])
	if fid == "" {
		return "", fmt.Errorf("the invocation %s is not valid, missing function_id", id)
	}
	logger.Debugf(ctx, "[consume][handle] getting function_url = %s/v1/faas/function/%s", APIURL, fid)
	code, body, err := callAPI(ctx, http.MethodGet, "/v1/faas/function/"+url.PathEscape(fid), nil)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("the function %s is not found", fid)
	}
	decoded, err := py.Decode(body)
	if err != nil {
		return "", err
	}
	function := py.AsDict(py.AsDict(decoded)["content"])
	language := strings.ToLower(py.AsStr(function["language"]))
	source := py.AsStr(function["code"])
	switch {
	case language == "":
		return "", fmt.Errorf("the function %s's definition is invalid: missing language", fid)
	case !IsLanguage(language):
		return "", fmt.Errorf("not supported language: %s", py.Str(function["language"]))
	case strings.TrimSpace(source) == "":
		return "", fmt.Errorf("the function %s's definition is invalid: missing code", fid)
	}
	var values []string
	for _, a := range py.AsList(content["args"]) {
		values = append(values, py.Str(py.AsDict(a)["value"]))
	}
	if err := checkArgs(fid, py.AsStr(function["regexp"]), values); err != nil {
		return "", err
	}
	main, err := Source(language, source, values, py.AsDict(function["env"]), py.AsDict(content["user_auth"]))
	if err != nil {
		return "", err
	}
	ext := Ext(language)
	file := filepath.Join(functionsDir, id+"."+ext)
	logger.Debugf(ctx, "[consume][handle] write function file : %s", file)
	if err := os.WriteFile(file, []byte(main), 0o600); err != nil {
		return "", err
	}
	out, ok := eval(ctx, ext, id)
	if ok {
		// the file of a function which failed is kept, to be able to look into it
		_ = os.Remove(file)
	}
	return out, nil
}

func checkArgs(fid, expr string, values []string) error {
	for _, v := range values {
		if _, err := py.Decode([]byte(v)); err != nil && util.IsForbidden(v) {
			return fmt.Errorf("forbidden argument(s) for the function %s", fid)
		}
	}
	if strings.TrimSpace(expr) == "" {
		return nil
	}
	// the expressions of the users may have lookarounds, unknown to regexp
	dotnet := strings.NewReplacer(`(?P<`, `(?<`, `\Z`, `\z`).Replace(expr)
	re, err := regexp2.Compile(`\A(?:`+dotnet+`)`, regexp2.None)
	if err != nil {
		return fmt.Errorf("the function %s's definition is invalid: regexp = %s: %w", fid, expr, err)
	}
	re.MatchTimeout = time.Second
	for _, v := range values {
		if ok, err := re.MatchString(v); err != nil || !ok {
			return fmt.Errorf("the function %s's definition forbid some arguments, regexp = %s", fid, expr)
		}
	}
	return nil
}

// Source is the program which defines the function, calls it and prints its result.
//
// The code of the function is a template too: it can use env, user_auth_key and
// user_auth_value. The values of the arguments come from any caller, so they are written
// afterwards, as string literals: they are neither evaluated by jinja nor by the language.
func Source(language, code string, args []string, env, auth py.Dict) (string, error) {
	if env == nil {
		env = py.Dict{}
	}
	mark := "cwcloud_call_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var program strings.Builder
	if err := programs.ExecuteTemplate(&program, "main."+Ext(language)+".tmpl", map[string]string{"Definition": code, "Call": mark}); err != nil {
		return "", err
	}
	key, value := any("X-Auth-Token"), env["AUTH_HEADER_VALUE"]
	if py.IsNotEmptyKey(env, "AUTH_HEADER_KEY") {
		key = env["AUTH_HEADER_KEY"]
	}
	if py.IsEmpty(value) && py.IsTrue(auth["is_authenticated"]) {
		key, value = auth["header_key"], auth["header_value"]
	}
	if py.IsEmpty(value) {
		key, value = "x-unauthenticated", "unauthenticated"
	}
	src, err := jinja.Render(program.String(), py.Dict{"user_auth_key": key, "user_auth_value": value, "env": env}, jinja.Options{Autoescape: true})
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(src, mark, call(language, args)), nil
}

func call(language string, args []string) string {
	l := make([]string, len(args))
	for i, a := range args {
		l[i] = literal(language, compact(a))
	}
	if language == "bash" {
		return strings.Join(append([]string{"handle"}, l...), " ")
	}
	return "handle(" + strings.Join(l, ",") + ")"
}

// compact removes the spaces of a JSON value, and leaves any other one as it is.
func compact(v string) string {
	d, err := py.DecodeOrdered([]byte(v))
	if err != nil {
		return v
	}
	b, err := py.JSON(d)
	if err != nil {
		return v
	}
	return string(b)
}

// literal is the double quoted string of the language.
func literal(language, v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case language == "bash":
			if r == 0 {
				continue
			}
			if r == '$' || r == '`' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// eval runs the script of the language, and tells whether the function succeeded.
func eval(ctx context.Context, ext, id string) (string, bool) {
	script := config.Path("runtime", ext+"_eval.sh")
	logger.Debugf(ctx, "[get_script_output] cmd = %s %s", script, id)
	var out, stderr bytes.Buffer
	// #nosec G204 -- running the functions of the users is the purpose of the consumer
	cmd := exec.CommandContext(ctx, "bash", script, id)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	// a process left in the background by the function doesn't hold the consumer
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		msg := stderr.String()
		if msg == "" {
			msg = err.Error()
		}
		logger.Errorf(ctx, "Command cmd=%s %s is failing with error: %s", script, id, msg)
		return stderr.String(), false
	}
	s := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(out.String())
	return strings.ToValidUTF8(s, "\uFFFD"), true
}
