// Package app assembles the API: the routes of every package and the middlewares.
package app

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/cors"

	"cwcloud-api/internal/api/account"
	"cwcloud-api/internal/api/ai"
	"cwcloud-api/internal/api/emailing"
	"cwcloud-api/internal/api/faas"
	"cwcloud-api/internal/api/infra"
	"cwcloud-api/internal/api/kube"
	"cwcloud-api/internal/api/support"
	"cwcloud-api/internal/api/system"
	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/ipguard"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/monitor"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/sysmetrics"
	"cwcloud-api/internal/web"
)

// Handler is the whole API.
func Handler() http.Handler {
	r := web.NewRouter()
	r.Mount(system.Routes()...)
	r.Mount(account.Routes()...)
	r.Mount(infra.Routes()...)
	r.Mount(kube.Routes()...)
	kube.Websockets(r)
	r.Mount(faas.Routes()...)
	r.Mount(ai.Routes()...)
	r.Mount(emailing.Routes()...)
	r.Mount(support.Routes()...)
	for _, op := range r.NotServed() {
		logger.Quiet(cid.Background(), logger.WARN, "[main] documented but not served: "+op)
	}

	h := ipguard.Middleware(r)
	h = web.Observe(h)
	if config.AppEnv == "local" || py.EnvBool("ENABLE_CORS_ALLOW_ALL", false) {
		h = cors.Handler(cors.Options{
			AllowOriginFunc:  func(*http.Request, string) bool { return true },
			AllowedMethods:   []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"},
			AllowedHeaders:   []string{"*"},
			AllowCredentials: true,
			MaxAge:           600,
		})(h)
	}
	return h
}

// StartWorkers starts what runs beside the requests.
func StartWorkers(ctx context.Context) {
	sysmetrics.Start(ctx)
	ipguard.StartSweeper(ctx)
	monitor.Start(ctx)
	drivers.StartStateUpgrade(ctx)
	drivers.StartPlugins(ctx)
}

// Serve runs the server until the context is over, then lets the running requests end.
func Serve(ctx context.Context, h http.Handler) error {
	srv := &http.Server{
		Addr:              py.Env("LISTEN_ADDR", "") + ":" + py.Env("LISTEN_PORT", "5000"),
		Handler:           h,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       time.Duration(py.EnvInt("UVICORN_TIMEOUT_KEEP_ALIVE", 30)) * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), time.Duration(py.EnvInt("UVICORN_TIMEOUT_GRACEFUL_SHUTDOWN", 10))*time.Second)
	defer cancel()
	return srv.Shutdown(stop)
}
