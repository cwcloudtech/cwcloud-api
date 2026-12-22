// Package k8s talks to the API server of the clusters, with the kubeconfig files of the
// users. The requests and the messages are those of the kubernetes python client.
package k8s

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/pyyaml"

	"golang.org/x/text/encoding/charmap"
)

// ErrYAML is a kubeconfig which can't be read.
var ErrYAML = errors.New("HTTP Error 400: Invalid yaml value")

// node is a part of the kubeconfig which knows its path, for the messages.
type node struct {
	name  string
	value any
}

func (n node) lookup(key string) any {
	if o, ok := n.value.(py.Obj); ok {
		return o.Get(key)
	}
	return nil
}

func (n node) missing(key string) error {
	return fmt.Errorf("Invalid kube-config file. Expected key %s in %s", key, n.name)
}

func (n node) get(key string) (node, error) {
	v := n.lookup(key)
	if v == nil {
		return node{}, n.missing(key)
	}
	return node{n.name + "/" + key, v}, nil
}

func (n node) str(key string) string {
	if v := n.lookup(key); v != nil {
		return py.Str(v)
	}
	return ""
}

func (n node) named(name string) (found node, ok bool, err error) {
	list, isList := n.value.([]any)
	if !isList {
		return found, false, fmt.Errorf("Invalid kube-config file. Expected %s to be a list", n.name)
	}
	for _, v := range list {
		o, _ := v.(py.Obj)
		if o.Get("name") == nil {
			return found, false, fmt.Errorf("Invalid kube-config file. Expected all values in %s list to have 'name' key", n.name)
		}
		if py.Str(o.Get("name")) != name {
			continue
		}
		if ok {
			return found, false, fmt.Errorf("Invalid kube-config file. Expected only one object with name %s in %s list", name, n.name)
		}
		found, ok = node{fmt.Sprintf("%s[name=%s]", n.name, name), o}, true
	}
	return found, ok, nil
}

func (n node) mustNamed(name string) (node, error) {
	v, ok, err := n.named(name)
	if err == nil && !ok {
		err = fmt.Errorf("Invalid kube-config file. Expected object with name %s in %s list", name, n.name)
	}
	return v, err
}

// Client calls the cluster of the current context of a kubeconfig.
type Client struct {
	Config any

	host          string
	authorization string
	tls           *tls.Config
	http          *http.Client
}

// requestTimeout bounds a call, but not the logs which are followed.
const requestTimeout = 60 * time.Second

// New reads a kubeconfig. Nothing is sent to the cluster, except for an oidc token which
// has to be refreshed.
func New(ctx context.Context, kubeconfig []byte) (*Client, error) {
	v, err := pyyaml.Load(kubeconfig)
	if err != nil {
		logger.Debugf(ctx, "[k8s] unreadable kubeconfig: %v", err)
		return nil, ErrYAML
	}
	if v == nil {
		return nil, errors.New("Invalid kube-config dict. No configuration found.")
	}
	root := node{"kube-config", v}
	current, err := root.get("current-context")
	if err != nil {
		return nil, err
	}
	contexts, err := root.get("contexts")
	if err != nil {
		return nil, err
	}
	named, err := contexts.mustNamed(py.Str(current.value))
	if err != nil {
		return nil, err
	}
	active, err := named.get("context")
	if err != nil {
		return nil, err
	}
	user := node{}
	if name := active.str("user"); name != "" && root.lookup("users") != nil {
		users, _ := root.get("users")
		entry, ok, err := users.named(name)
		if err != nil {
			return nil, err
		}
		if ok {
			if user, err = entry.get("user"); err != nil {
				return nil, err
			}
		}
	}
	clusters, err := root.get("clusters")
	if err != nil {
		return nil, err
	}
	target, err := active.get("cluster")
	if err != nil {
		return nil, err
	}
	entry, err := clusters.mustNamed(py.Str(target.value))
	if err != nil {
		return nil, err
	}
	cluster, err := entry.get("cluster")
	if err != nil {
		return nil, err
	}

	c := &Client{Config: v, host: "http://localhost", tls: &tls.Config{MinVersion: tls.VersionTLS12}}
	if s := cluster.str("server"); s != "" {
		c.host = strings.TrimRight(s, "/")
	}
	if c.authorization, err = authorization(ctx, user); err != nil {
		return nil, err
	}
	if err := c.secure(cluster, user); err != nil {
		return nil, err
	}
	c.http = &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: time.Duration(config.HTTPTimeout) * time.Second}).DialContext,
		TLSClientConfig:       c.tls,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: requestTimeout,
		IdleConnTimeout:       10 * time.Second,
		ForceAttemptHTTP2:     true,
	}}
	return c, nil
}

// Close ends the idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// pemData is the decoded value of <key>-data. A path would be read on the disk of the API,
// which isn't the one of the user who sent the file: it's never followed.
func pemData(n node, key string) ([]byte, error) {
	if s := n.str(key + "-data"); s != "" {
		b, err := base64.StdEncoding.DecodeString(strings.Join(py.Split(s), ""))
		if err != nil {
			return nil, fmt.Errorf("Invalid kube-config file. %s-data is not in base64", key)
		}
		return b, nil
	}
	if n.lookup(key+"-data") == nil && n.str(key) != "" {
		return nil, fmt.Errorf("File does not exist: %s", n.str(key))
	}
	return nil, nil
}

func (c *Client) secure(cluster, user node) error {
	c.tls.InsecureSkipVerify = py.Deref(cluster.lookup("insecure-skip-tls-verify")) == true
	c.tls.ServerName = cluster.str("tls-server-name")
	if !strings.HasPrefix(c.host, "https") {
		return nil
	}
	ca, err := pemData(cluster, "certificate-authority")
	if err != nil {
		return err
	}
	if ca != nil {
		c.tls.RootCAs = x509.NewCertPool()
		if !c.tls.RootCAs.AppendCertsFromPEM(ca) {
			return errors.New("Invalid kube-config file. No certificate in certificate-authority-data")
		}
	}
	cert, err := pemData(user, "client-certificate")
	if err != nil {
		return err
	}
	key, err := pemData(user, "client-key")
	if err != nil || cert == nil {
		return err
	}
	if key == nil {
		key = cert
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return errors.New("Invalid kube-config file. The client certificate and its key can't be loaded")
	}
	c.tls.Certificates = []tls.Certificate{pair}
	return nil
}

// authorization is the header of the first credential among: auth-provider, token, user
// and password. The exec plugins are commands: the ones of an uploaded file aren't run.
func authorization(ctx context.Context, user node) (string, error) {
	if user.lookup("auth-provider") != nil {
		provider, _ := user.get("auth-provider")
		token, err := providerToken(ctx, provider)
		if err != nil {
			return "", err
		}
		if token != "" {
			return "Bearer " + token, nil
		}
	}
	if token := user.str("token"); token != "" {
		return "Bearer " + token, nil
	}
	if user.lookup("token") == nil && user.lookup("tokenFile") != nil {
		return "", fmt.Errorf("[Errno 2] No such file or directory: '%s'", user.str("tokenFile"))
	}
	if user.lookup("exec") != nil {
		logger.Errorf(ctx, "[k8s] the exec plugins of the kubeconfig files aren't run: use a token or a client certificate")
	}
	if user.lookup("username") != nil && user.lookup("password") != nil {
		return "Basic " + base64.StdEncoding.EncodeToString(latin1(user.str("username")+":"+user.str("password"))), nil
	}
	return "", nil
}

// latin1 is the encoding of the python client. A text it can't write stays in UTF-8.
func latin1(s string) []byte {
	b := []byte{}
	for _, r := range s {
		c, ok := charmap.ISO8859_1.EncodeRune(r)
		if !ok {
			return []byte(s)
		}
		b = append(b, c)
	}
	return b
}

func providerToken(ctx context.Context, provider node) (string, error) {
	name := provider.str("name")
	settings := node{provider.name + "/config", provider.lookup("config")}
	switch name {
	case "gcp", "azure":
		token := settings.str("access-token")
		expiry := settings.str(map[string]string{"gcp": "expiry", "azure": "expires-on"}[name])
		if token == "" && name == "azure" {
			return "", nil
		}
		if token == "" || expired(expiry) {
			return "", fmt.Errorf("the %s token of the kubeconfig is missing or has expired", name)
		}
		return token, nil
	case "oidc":
		if settings.value == nil {
			return "", nil
		}
		return oidcToken(ctx, settings)
	}
	return "", nil
}

func expired(v string) bool {
	if v == "" {
		return false
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(n, 0).Before(time.Now())
	}
	for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
		if t, err := time.Parse(l, v); err == nil {
			return !t.Add(-5 * time.Minute).After(time.Now())
		}
	}
	return true
}

func oidcToken(ctx context.Context, settings node) (string, error) {
	if settings.lookup("id-token") == nil {
		return "", settings.missing("id-token")
	}
	token := settings.str("id-token")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", nil
	}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", nil
	}
	var c struct {
		Exp *float64 `json:"exp"`
	}
	if err := json.Unmarshal(claims, &c); err != nil {
		return "", errors.New("the id-token of the kubeconfig can't be read")
	}
	if c.Exp == nil || time.Unix(int64(*c.Exp), 0).After(time.Now().Add(5*time.Minute)) {
		return token, nil
	}
	fresh, err := refreshOIDC(ctx, settings)
	if err != nil {
		return "", fmt.Errorf("the id-token of the kubeconfig has expired and can't be refreshed: %w", err)
	}
	return fresh, nil
}

func refreshOIDC(ctx context.Context, settings node) (string, error) {
	t := &tls.Config{MinVersion: tls.VersionTLS12}
	ca, err := pemData(settings, "idp-certificate-authority")
	if err != nil {
		return "", err
	}
	if ca != nil {
		t.RootCAs = x509.NewCertPool()
		t.RootCAs.AppendCertsFromPEM(ca)
	}
	client := &http.Client{
		Timeout:   time.Duration(config.HTTPTimeout) * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: t, DisableKeepAlives: true},
	}
	call := func(method, target string, form url.Values, dst any) error {
		req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(form.Encode()))
		if err != nil {
			return errors.New("invalid URL")
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.SetBasicAuth(url.QueryEscape(settings.str("client-id")), url.QueryEscape(settings.str("client-secret")))
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("the provider answered %d", resp.StatusCode)
		}
		return json.NewDecoder(resp.Body).Decode(dst)
	}
	var known struct {
		Endpoint string `json:"token_endpoint"`
	}
	if err := call(http.MethodGet, strings.TrimRight(settings.str("idp-issuer-url"), "/")+"/.well-known/openid-configuration", nil, &known); err != nil {
		return "", err
	}
	var fresh struct {
		Token string `json:"id_token"`
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {settings.str("refresh-token")}}
	if err := call(http.MethodPost, known.Endpoint, form, &fresh); err != nil {
		return "", err
	}
	if fresh.Token == "" {
		return "", errors.New("no id_token in the answer")
	}
	return fresh.Token, nil
}
