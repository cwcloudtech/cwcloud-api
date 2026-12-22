// Command scheduler invokes the functions of the FaaS engine on time.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cwcloud-api/internal/adapters/pubsub"
	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/faas"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/notify"
	"cwcloud-api/internal/obs"
)

func main() {
	ctx, stop := signal.NotifyContext(cid.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	faas.WaitStartup(ctx.Done())
	flush, err := obs.Setup(ctx)
	if err != nil {
		logger.Errorf(ctx, "[scheduler] %v", err)
		notify.Flush(5 * time.Second)
		os.Exit(1)
	}
	s := faas.NewScheduler()
	go pubsub.Run(ctx, faas.TriggersGroup, faas.TriggersChannel, s.Handle)
	s.Run(ctx)
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = flush(c)
	notify.Flush(5 * time.Second)
}
