// Command api is the CWCloud API.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cwcloud-api/internal/app"
	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/notify"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/support"
)

func main() {
	if err := run(); err != nil {
		logger.Errorf(cid.Background(), "[main] %v", err)
		notify.Flush(5 * time.Second)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(cid.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Public(ctx, logger.INFO, fmt.Sprintf("[main] the application is starting with version = %s", config.AppVersion))
	flush, err := obs.Setup(ctx)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = flush(c)
		notify.Flush(5 * time.Second)
	}()
	if err := db.Connect(ctx); err != nil {
		return err
	}
	mail.OpenContactFormTicket = support.OpenContactFormTicket
	h := app.Handler()
	app.StartWorkers(ctx)
	return app.Serve(ctx, h)
}
