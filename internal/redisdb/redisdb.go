// Package redisdb is the shared Redis client (REDIS_URL or REDIS_HOST, REDIS_PASSWORD).
package redisdb

import (
	"errors"
	"net"
	"os"
	"strings"
	"sync"

	"github.com/redis/go-redis/v9"

	"cwcloud-api/internal/py"
)

// Addr is the host:port of the server, 6379 by default.
func Addr() (string, error) {
	u := os.Getenv("REDIS_URL")
	if py.IsEmpty(u) {
		u = os.Getenv("REDIS_HOST")
	}
	if py.IsEmpty(u) {
		return "", errors.New("The redis host is not set")
	}
	host, port, ok := strings.Cut(u, ":")
	if !ok {
		port = "6379"
	}
	if !py.IsNumeric(port) {
		return "", errors.New("The redis port must be an integer value")
	}
	return net.JoinHostPort(host, port), nil
}

// Client is the shared client.
var Client = sync.OnceValue(func() *redis.Client {
	addr, err := Addr()
	if err != nil {
		panic(err)
	}
	o := &redis.Options{Addr: addr}
	if p := os.Getenv("REDIS_PASSWORD"); py.IsEnabled(p) {
		o.Password = p
	}
	return redis.NewClient(o)
})
