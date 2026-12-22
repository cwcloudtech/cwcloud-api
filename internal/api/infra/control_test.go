package infra

import "testing"

// The expected addresses are those of uvicorn's ProxyHeadersMiddleware.
func TestPeer(t *testing.T) {
	defer func(v []string) { trustedProxies = v }(trustedProxies)
	for _, c := range []struct {
		trusted   []string
		remote    string
		forwarded []string
		want      string
	}{
		{[]string{"127.0.0.1"}, "10.0.0.1:5", []string{"9.9.9.9"}, "10.0.0.1"},
		{[]string{"127.0.0.1"}, "127.0.0.1:5", nil, "127.0.0.1"},
		{[]string{"127.0.0.1"}, "127.0.0.1:5", []string{"9.9.9.9, 8.8.8.8"}, "8.8.8.8"},
		{[]string{"127.0.0.1", " 10.0.0.0/8"}, "10.2.0.1:5", []string{"9.9.9.9, 10.1.1.1"}, "9.9.9.9"},
		{[]string{"127.0.0.1", "10.0.0.0/8"}, "10.2.0.1:5", []string{"10.3.3.3", "10.1.1.1:80"}, "10.3.3.3"},
		{[]string{"*"}, "7.7.7.7:5", []string{"9.9.9.9, 8.8.8.8"}, "9.9.9.9"},
		{[]string{"127.0.0.1"}, "127.0.0.1:5", []string{""}, "127.0.0.1"},
	} {
		trustedProxies = c.trusted
		if got := peer(c.remote, c.forwarded); got != c.want {
			t.Errorf("%v %s %v: got %s, want %s", c.trusted, c.remote, c.forwarded, got, c.want)
		}
	}
}
