// Package sysmetrics publishes the metrics of the node: cpu, memory, swap, disk.
package sysmetrics

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
)

var (
	cpuAll       = obs.NewGauge("cpu_all", "cpu usage in percent")
	ramTotal     = obs.NewGauge("ram_total", "total of ram")
	ramAvailable = obs.NewGauge("ram_available", "available ram")
	ramPercent   = obs.NewGauge("ram_percent", "percent ram")
	diskFree     = obs.NewGauge("disk_free", "free storage's space")
	diskUsed     = obs.NewGauge("disk_used", "used storage's space")
	diskPercent  = obs.NewGauge("disk_percent", "percent storage's space")
	diskTotal    = obs.NewGauge("disk_total", "total storage's space")
	swapFree     = obs.NewGauge("swap_free", "free swap")
	swapUsed     = obs.NewGauge("swap_used", "used swap")
	swapTotal    = obs.NewGauge("swap_total", "total swap")
	swapPercent  = obs.NewGauge("swap_percent", "percent swap")
)

// Start collects them every LOOP_WAIT_TIME seconds, in the background.
func Start(ctx context.Context) {
	wait := time.Duration(max(py.EnvInt("LOOP_WAIT_TIME", 10), 1)) * time.Second
	go func() {
		for ctx.Err() == nil {
			collect()
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}()
}

func collect() {
	ctx, span := obs.Span(cid.Background(), "metrics", "asyncworker", "")
	defer span.End()
	if p, err := cpu.PercentWithContext(ctx, time.Second, false); err == nil && len(p) > 0 {
		cpuAll.Set(ctx, math.Round(p[0]*10)/10, nil)
	}
	if m, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		// in human units: the number of "15.5G", as ever
		ramTotal.Set(ctx, Bytes2Human(m.Total), nil)
		ramAvailable.Set(ctx, Bytes2Human(m.Available), nil)
		ramPercent.Set(ctx, percent(m.Used, m.Total), nil)
	}
	if s, err := mem.SwapMemoryWithContext(ctx); err == nil {
		swapFree.Set(ctx, Bytes2Human(s.Free), nil)
		swapUsed.Set(ctx, Bytes2Human(s.Used), nil)
		swapTotal.Set(ctx, Bytes2Human(s.Total), nil)
		swapPercent.Set(ctx, math.Round(percent(s.Used, s.Total)*10)/10, nil)
	}
	if d, err := disk.UsageWithContext(ctx, "/"); err == nil {
		const gb = 1 << 30
		diskFree.Set(ctx, float64(d.Free)/gb, nil)
		diskUsed.Set(ctx, float64(d.Used)/gb, nil)
		diskTotal.Set(ctx, float64(d.Total)/gb, nil)
		diskPercent.Set(ctx, percent(d.Used, d.Total), nil)
	}
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

// Bytes2Human formats a size: 1.9G, 530.9M, 0.0B.
func Bytes2Human(n uint64) string {
	symbols := "KMGTPEZY"
	for i := len(symbols) - 1; i >= 0; i-- {
		if p := math.Pow(1024, float64(i+1)); float64(n) >= p {
			return fmt.Sprintf("%.1f%c", float64(n)/p, symbols[i])
		}
	}
	return fmt.Sprintf("%.1fB", float64(n))
}
