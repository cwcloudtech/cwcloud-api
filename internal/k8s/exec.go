package k8s

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"cwcloud-api/internal/py"
)

const (
	stdoutChannel = 1
	stderrChannel = 2
	// execTimeout bounds a command: what it wrote until then is returned.
	execTimeout = 60 * time.Second
	// maxOutput bounds what is kept of the output of a command.
	maxOutput = 16 << 20
)

// Exec runs a shell command in a pod: its output and its errors, in their order.
func (c *Client) Exec(ctx context.Context, namespace, pod, container, command string) (string, error) {
	q := url.Values{"command": {"/bin/sh", "-c", command}, "stderr": {"True"}, "stdin": {"False"}, "stdout": {"True"}, "tty": {"False"}}
	if py.IsNotBlank(container) {
		q.Set("container", container)
	}
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, TLSClientConfig: c.tls.Clone(), Subprotocols: []string{"v4.channel.k8s.io"}, HandshakeTimeout: 30 * time.Second}
	h := http.Header{"User-Agent": {"cwcloud-api"}}
	if c.authorization != "" {
		h.Set("Authorization", c.authorization)
	}
	conn, resp, err := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(c.host, "http")+Path("api", "v1", "namespaces", namespace, "pods", pod, "exec")+"?"+q.Encode(), h)
	if err != nil {
		reason := err.Error()
		if resp != nil {
			body, _ := io.ReadAll(resp.Body)
			said := "None"
			if len(body) > 0 {
				said = text(body)
			}
			reason = fmt.Sprintf("Handshake status %s -+-+- {%s} -+-+- %s", resp.Status, headers(resp.Header), said)
		}
		return "", &APIError{Reason: reason}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	var out bytes.Buffer
	for out.Len() < maxOutput {
		_, data, err := conn.ReadMessage()
		if err != nil {
			var closed *websocket.CloseError
			if errors.As(err, &closed) || ctx.Err() != nil || errors.Is(err, io.EOF) {
				break
			}
			return "", &APIError{Reason: err.Error()}
		}
		if len(data) > 1 && (data[0] == stdoutChannel || data[0] == stderrChannel) {
			out.Write(data[1:])
		}
	}
	return text(out.Bytes()), nil
}
