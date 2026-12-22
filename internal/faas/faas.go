// Package faas is what the API, the consumer and the scheduler share about the
// serverless functions: the settings, the languages, the states of an invocation,
// the cron expressions and the callbacks.
package faas

import (
	"strings"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/py"
)

// The settings. The groups and the channels are those of the broker.
var (
	APIURL     = py.Env("FAAS_API_URL", config.APIURL())
	APIToken   = py.Env("FAAS_API_TOKEN", "changeit")
	MaxResults = py.EnvInt("API_MAX_RESULTS", 100)

	ConsumerGroup   = py.Env("CONSUMER_GROUP", "faas")
	ConsumerChannel = py.Env("CONSUMER_CHANNEL", "faas")
	TriggersGroup   = py.Env("TRIGGERS_GROUP", "faastriggers")
	TriggersChannel = py.Env("TRIGGERS_CHANNEL", "faastriggers")
	// SleepTime is the period after which the scheduler reads all the triggers again,
	// in case a message was lost.
	SleepTime = time.Duration(py.EnvInt("CONSUMER_SLEEP_TIME", 3600)) * time.Second
)

// The states of an invocation.
const (
	InProgress = "in_progress"
	Complete   = "complete"
	Failed     = "error"
)

var (
	// Languages are the supported ones.
	Languages = []string{"python", "go", "javascript", "bash"}
	// TriggerKinds are the supported kinds of trigger.
	TriggerKinds = []string{"cron", "schedule"}

	callbackTypes = []string{"http", "websocket", "mqtt"}
	states        = []string{Complete, InProgress, Failed}
)

func known(v any, values []string) bool {
	s, ok := py.Deref(v).(string)
	if !ok {
		return false
	}
	for _, x := range values {
		if strings.EqualFold(s, x) {
			return true
		}
	}
	return false
}

// IsLanguage tells whether the language is supported, whatever its case.
func IsLanguage(v any) bool { return known(v, Languages) }

// IsCallbackType tells whether the callback type is supported.
func IsCallbackType(v any) bool { return known(v, callbackTypes) }

// IsState tells whether it's a state of an invocation.
func IsState(v any) bool { return known(v, states) }

// IsTriggerKind tells whether the kind of trigger is supported.
func IsTriggerKind(v any) bool { return known(v, TriggerKinds) }

// Ext is the extension of the source files of a language.
func Ext(language string) string {
	switch strings.ToLower(language) {
	case "go":
		return "go"
	case "javascript":
		return "js"
	case "bash":
		return "sh"
	}
	return "py"
}

// RestructureCallbacks moves the single callback of the oldest functions to the list.
func RestructureCallbacks(content py.Dict) py.Dict {
	url, ok := content["callback_url"]
	token, ok2 := content["callback_authorization_header"]
	if ok && ok2 {
		delete(content, "callback_url")
		delete(content, "callback_authorization_header")
		content["callbacks"] = []any{py.Dict{"endpoint": url, "token": token, "type": "http"}}
	}
	return content
}

// WaitStartup waits for FAAS_WAIT_STARTUP_TIME seconds, or until done is closed: the
// workers start after the API.
func WaitStartup(done <-chan struct{}) {
	n := py.EnvInt("FAAS_WAIT_STARTUP_TIME", 0)
	if n <= 0 {
		return
	}
	select {
	case <-done:
	case <-time.After(time.Duration(n) * time.Second):
	}
}
