package kube

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/k8s"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

const (
	pingEvery    = 20 * time.Second
	writeTimeout = 20 * time.Second
	maxMessage   = 16 << 20
)

// Websockets adds the logs and the terminal of the pods.
func Websockets(r *web.Router) {
	const pod = "/admin/kubernetes/object/cluster/{cluster_id}/pods/{pod_name}"
	r.Raw(http.MethodGet, pod+"/logs/ws", endpoint(followLogs))
	r.Raw(http.MethodGet, pod+"/terminal/ws", endpoint(terminal))
}

type target struct {
	clusterID                 int64
	pod, namespace, container string
	tail                      int64
}

// hijackable gives the connection to the upgrader, under the recorders.
type hijackable struct{ http.ResponseWriter }

func (h hijackable) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(h.ResponseWriter).Hijack()
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if b, err := py.JSON(body); err == nil {
		_, _ = w.Write(b) // #nosec G705 -- JSON, never read as a page
	}
}

// upgrade opens the websocket. Any origin is accepted: the credential is never a cookie.
func upgrade(w http.ResponseWriter, r *http.Request, protocol string) (*websocket.Conn, error) {
	h := http.Header{}
	if protocol != "" {
		h.Set("Sec-WebSocket-Protocol", protocol)
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	return up.Upgrade(hijackable{w}, r, h)
}

func endpoint(serve func(*session, target)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			answer(w, http.StatusNotFound, py.Dict{"detail": "Not Found"})
			return
		}
		c := web.NewCtx(w, r)
		echo, refusal := web.AdminWS(c)
		if refusal != nil {
			answer(w, refusal.Status, refusal.Body)
			return
		}
		t, ok := targetOf(r)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, err := upgrade(w, r, echo)
		if err != nil {
			logger.Warnf(c.Context(), "[kubernetes] websocket refused: %v", err)
			return
		}
		s := newSession(c.Context(), conn)
		defer s.close()
		serve(s, t)
	}
}

func targetOf(r *http.Request) (t target, ok bool) {
	q := r.URL.Query()
	id, err := strconv.ParseInt(r.PathValue("cluster_id"), 10, 32)
	if err != nil || !q.Has("namespace") {
		return t, false
	}
	t = target{id, r.PathValue("pod_name"), q.Get("namespace"), q.Get("container_name"), 100}
	if strings.HasSuffix(r.URL.Path, "/logs/ws") && q.Has("tail_lines") {
		if t.tail, err = strconv.ParseInt(q.Get("tail_lines"), 10, 64); err != nil {
			return t, false
		}
	}
	return t, true
}

type message struct {
	binary bool
	data   []byte
}

// session is an open websocket. Its context ends with the connection.
type session struct {
	ctx      context.Context
	cancel   context.CancelFunc
	conn     *websocket.Conn
	incoming chan message
}

func newSession(ctx context.Context, conn *websocket.Conn) *session {
	s := &session{conn: conn, incoming: make(chan message)}
	s.ctx, s.cancel = context.WithCancel(ctx)
	conn.SetReadLimit(maxMessage)
	alive := func(string) error { return conn.SetReadDeadline(time.Now().Add(2 * pingEvery)) }
	_ = alive("")
	conn.SetPongHandler(alive)
	go func() {
		defer s.cancel()
		for {
			kind, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			select {
			case s.incoming <- message{kind == websocket.BinaryMessage, data}:
			case <-s.ctx.Done():
				return
			}
			_ = alive("")
		}
	}()
	go func() {
		tick := time.NewTicker(pingEvery)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout))
			case <-s.ctx.Done():
				return
			}
		}
	}()
	return s
}

func (s *session) close() {
	_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeTimeout))
	// the answer of the client is awaited: a sudden end could lose the last messages
	wait := time.After(2 * time.Second)
	for open := true; open; {
		select {
		case <-s.incoming:
		case <-s.ctx.Done():
			open = false
		case <-wait:
			open = false
		}
	}
	s.cancel()
	_ = s.conn.Close()
}

func (s *session) text(v string) bool {
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return s.conn.WriteMessage(websocket.TextMessage, []byte(v)) == nil
}

func (s *session) json(o py.Obj) bool { return s.text(py.MustDumps(o)) }

func (s *session) ko(text, i18nCode string) { s.json(web.KO(s.ctx, text, i18nCode)) }

func (s *session) output(text string) bool {
	return s.json(py.Obj{{K: "type", V: "output"}, {K: "data", V: text}})
}

func (s *session) prompt(dir string) bool {
	return s.json(py.Obj{{K: "type", V: "prompt"}, {K: "data", V: "$ " + dir + " "}})
}

// client connects to the cluster, or tells why it can't.
func (s *session) client(id int64, failure, i18nCode string) *k8s.Client {
	fail := func(err error) *k8s.Client {
		s.ko(failure+err.Error(), i18nCode)
		return nil
	}
	internal := func(err error) *k8s.Client {
		logger.Errorf(s.ctx, "[kubernetes] %s%v", failure, err)
		return fail(errors.New("internal error"))
	}
	cluster, err := clusterByID(s.ctx, id)
	if err != nil {
		return internal(err)
	}
	if cluster == nil {
		s.ko("Cluster not found", "cluster_not_found")
		return nil
	}
	file, err := kubeconfigOf(s.ctx, cluster)
	if err != nil {
		return internal(err)
	}
	if file == nil {
		s.ko("Kubeconfig file not found", "kubeconfig_not_found")
		return nil
	}
	client, err := k8s.New(s.ctx, file.Content)
	if err != nil {
		return fail(err)
	}
	return client
}

func followLogs(s *session, t target) {
	const failure, code = "Failed to stream pod logs: ", "error_while_getting_pod_logs"
	client := s.client(t.clusterID, failure, code)
	if client == nil {
		return
	}
	defer client.Close()
	go func() {
		for {
			select {
			case <-s.incoming:
			case <-s.ctx.Done():
				return
			}
		}
	}()
	logs, err := client.Logs(s.ctx, t.namespace, t.pod, t.container, t.tail)
	if err != nil {
		var e *k8s.APIError
		if !errors.As(err, &e) {
			s.ko(failure+err.Error(), code)
			return
		}
		text, err := e.Message()
		if err != nil {
			text = err.Error()
		}
		s.ko(text, code)
		return
	}
	defer logs.Close()
	lines := bufio.NewReader(logs)
	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 {
			if !utf8.Valid(line) {
				line = []byte(string([]rune(string(line))))
			}
			if !s.text(string(line)) {
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && s.ctx.Err() == nil {
				s.ko(failure+err.Error(), code)
			}
			return
		}
	}
}

// pyText is str() of a value which comes from JSON.
func pyText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	s, err := jinja.RenderOrdered("{{ v }}", py.Obj{{K: "v", V: v}})
	if err != nil {
		return py.Str(v)
	}
	return s
}

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case string:
		return "str"
	case []any:
		return "list"
	case float64:
		return "float"
	}
	return "int"
}

// parse reads a message of the client.
func parse(m message) (py.Obj, error) {
	if m.binary {
		return nil, errors.New("'text'")
	}
	v, err := py.DecodeOrdered(m.data)
	if err != nil {
		text, pos := py.JSONError(m.data)
		if text == "" {
			return nil, err
		}
		before := []rune(string(m.data))
		before = before[:min(pos, len(before))]
		line, column := 1, 1
		for _, r := range before {
			if column++; r == '\n' {
				line, column = line+1, 1
			}
		}
		return nil, fmt.Errorf("%s: line %d column %d (char %d)", text, line, column, pos)
	}
	o, ok := v.(py.Obj)
	if !ok {
		return nil, fmt.Errorf("'%s' object has no attribute 'get'", typeName(v))
	}
	return o, nil
}

func terminal(s *session, t target) {
	client := s.client(t.clusterID, "Failed to start terminal session: ", "error_while_getting_pod_terminal")
	if client == nil {
		return
	}
	defer client.Close()
	dir := "/"
	for open := s.prompt(dir); open; {
		var m message
		select {
		case m = <-s.incoming:
		case <-s.ctx.Done():
			return
		}
		o, err := parse(m)
		if err != nil {
			open = s.json(py.Obj{{K: "type", V: "error"}, {K: "message", V: "Error processing message: " + err.Error()}})
			continue
		}
		switch o.Get("type") {
		case "command":
			command := ""
			if v, ok := o.Dict()["data"]; ok {
				command = pyText(v)
			}
			var text string
			text, dir = s.run(client, t, dir, command)
			open = s.output(text) && s.prompt(dir)
		case "interrupt":
			open = s.output("^C\n") && s.prompt(dir)
		case "eof":
			return
		}
	}
}

// run executes a command in the current directory, and returns its output and the
// directory of the next one.
func (s *session) run(client *k8s.Client, t target, dir, command string) (string, string) {
	out, err := client.Exec(s.ctx, t.namespace, t.pod, t.container, "cd "+dir+" && "+command)
	if err != nil {
		return "Error executing command: " + err.Error() + "\n", dir
	}
	// an output in JSON is shown like python does
	if json.Valid([]byte(out)) {
		if v, err := py.DecodeOrdered([]byte(out)); err == nil {
			if out = ""; v != nil {
				out = pyText(v)
			}
		}
	}
	if out != "" {
		return out, dir
	}
	command = py.Strip(command)
	if !strings.HasPrefix(command, "cd ") {
		return "Command executed successfully (no output)\n", dir
	}
	switch to := py.Strip(command[3:]); {
	case strings.HasPrefix(to, "/"):
		dir = to
	case to == "..":
		if dir = dir[:max(strings.LastIndex(dir, "/"), 0)]; dir == "" {
			dir = "/"
		}
	case to == ".":
	case to == "~":
		dir = "/root"
	case strings.HasSuffix(dir, "/"):
		dir += to
	default:
		dir += "/" + to
	}
	return "Changed directory to: " + dir + "\n", dir
}
