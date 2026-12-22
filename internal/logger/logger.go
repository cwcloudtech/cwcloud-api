// Package logger writes the logs of the application: same lines, levels and JSON
// format as ever, on stdout, through OTLP when it's configured, and to Slack and
// Discord for those which deserve it.
package logger

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/notify"
	"cwcloud-api/internal/py"
)

// The levels.
const (
	DEBUG = "DEBUG"
	INFO  = "INFO"
	WARN  = "WARN"
	ERROR = "ERROR"
)

var (
	// Level is the LOG_LEVEL.
	Level   = py.Env("LOG_LEVEL", "INFO")
	asJSON  = os.Getenv("LOG_FORMAT") == "json"
	notifOn = py.EnvBool("SLACK_TRIGGER", false) || py.EnvBool("DISCORD_TRIGGER", false)

	mu  sync.Mutex
	out io.Writer = output()
	// otlp is set once the OTLP exporter is there.
	otlp bool
)

func output() io.Writer {
	if IsError(Level) {
		return os.Stderr
	}
	return os.Stdout
}

func init() {
	notify.OnError(func(err error) { Quiet(context.Background(), WARN, "[notify] "+err.Error()) })
}

// EnableOTLP also sends the logs to the global OpenTelemetry logger provider.
func EnableOTLP() { otlp = true }

func in(level string, levels ...string) bool {
	l := strings.ToLower(level)
	for _, x := range levels {
		if x == l {
			return true
		}
	}
	return false
}

// IsDebug, IsWarn and IsError classify a level name.
func IsDebug(level string) bool { return in(level, "debug", "notice") }

// IsWarn tells whether it's a warning level.
func IsWarn(level string) bool { return in(level, "warning", "warn") }

// IsError tells whether it's an error level.
func IsError(level string) bool { return in(level, "error", "fatal", "crit") }

// Value orders the levels: 0 for debug, 1 info, 2 warning, 3 error.
func Value(level string) int {
	switch {
	case IsDebug(level):
		return 0
	case IsWarn(level):
		return 2
	case IsError(level):
		return 3
	}
	return 1
}

func color(level string) string {
	switch Value(level) {
	case 0:
		return "#D4D5D7"
	case 2:
		return "#FDCB94"
	case 3:
		return "#D80020"
	}
	return "#95C8F3"
}

var pyLevels = [...]string{"DEBUG", "INFO", "WARNING", "ERROR"}
var severities = [...]otellog.Severity{otellog.SeverityDebug, otellog.SeverityInfo, otellog.SeverityWarn, otellog.SeverityError}

// Enabled tells whether a message of this level is written.
func Enabled(level string) bool { return Value(level) >= Value(Level) }

// Quiet writes the log without any notification. The message is a string or a
// py.Dict / py.Obj.
func Quiet(ctx context.Context, level string, message any) string {
	date, id := py.NowISO(), cid.Get(ctx)
	var line string
	if asJSON {
		var o any
		switch m := message.(type) {
		case py.Dict:
			c := py.Dict{"level": level, "time": date, "cid": id}
			for k, v := range m {
				if _, own := c[k]; !own {
					c[k] = v
				}
			}
			o = c
		case py.Obj:
			c := make(py.Obj, 0, len(m)+3)
			for _, kv := range m {
				if kv.K != "level" && kv.K != "time" && kv.K != "cid" {
					c = append(c, kv)
				}
			}
			o = append(c, py.KV{K: "level", V: level}, py.KV{K: "time", V: date}, py.KV{K: "cid", V: id})
		default:
			o = py.Obj{{K: "body", V: py.Str(m)}, {K: "level", V: level}, {K: "time", V: date}, {K: "cid", V: id}}
		}
		line = py.MustDumps(o)
	} else {
		line = fmt.Sprintf("[%s][%s][%s] %s", level, date, id, py.Str(message))
	}
	if !Enabled(level) {
		return line
	}
	v := Value(level)
	mu.Lock()
	fmt.Fprintf(out, "%s:root:%s\n", pyLevels[v], line)
	mu.Unlock()
	if otlp {
		if ctx == nil {
			ctx = context.Background()
		}
		var r otellog.Record
		r.SetTimestamp(time.Now())
		r.SetSeverity(severities[v])
		r.SetSeverityText(pyLevels[v])
		r.SetBody(attribute.StringValue(line))
		global.Logger("root").Emit(ctx, r)
	}
	return line
}

// Log writes the log, and posts it to Slack and Discord when SLACK_TRIGGER or
// DISCORD_TRIGGER is on and the level is at least LOG_LEVEL.
func Log(ctx context.Context, level string, message any) { send(ctx, level, message, false) }

// Public is Log for a message which also goes to the public channels.
func Public(ctx context.Context, level string, message any) { send(ctx, level, message, true) }

func send(ctx context.Context, level string, message any, public bool) {
	line := Quiet(ctx, level, message)
	if notifOn && Enabled(level) {
		notify.Send(notify.Notice{Level: level, Color: color(level), Text: line, Public: public})
	}
}

// Debugf, Infof, Warnf and Errorf format the message.
func Debugf(ctx context.Context, format string, a ...any) {
	if Enabled(DEBUG) {
		Log(ctx, DEBUG, fmt.Sprintf(format, a...))
	}
}

// Infof logs at the INFO level.
func Infof(ctx context.Context, format string, a ...any) { Log(ctx, INFO, fmt.Sprintf(format, a...)) }

// Warnf logs at the WARN level.
func Warnf(ctx context.Context, format string, a ...any) { Log(ctx, WARN, fmt.Sprintf(format, a...)) }

// Errorf logs at the ERROR level.
func Errorf(ctx context.Context, format string, a ...any) { Log(ctx, ERROR, fmt.Sprintf(format, a...)) }

// Access writes the access log line of a request.
func Access(client, method, target, proto string, status int, reason string) {
	if Value(Level) > 1 {
		return
	}
	mu.Lock()
	fmt.Fprintf(out, "INFO:     %s - \"%s %s %s\" %d %s\n", client, method, target, proto, status, reason)
	mu.Unlock()
}
