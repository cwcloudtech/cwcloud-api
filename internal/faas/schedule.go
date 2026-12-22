package faas

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"cwcloud-api/internal/adapters/pubsub"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
)

const (
	// misfire is how late a run can start: after it, it's skipped.
	misfire = time.Second
	// maxInvocations is how many invocations are sent at the same time.
	maxInvocations = 10
	firstRetry     = 2 * time.Second
	lastRetry      = time.Minute
)

var scheduleCounter = obs.NewCounter("scheduler", "scheduler counter")

type job struct {
	trigger py.Dict
	cron    *Cron
	next    time.Time
}

// Scheduler invokes the functions of the triggers.
type Scheduler struct {
	reload chan struct{}
	slots  chan struct{}
	jobs   []*job
	last   time.Time
	wg     sync.WaitGroup
}

// NewScheduler creates a scheduler, which reads the triggers when it runs.
func NewScheduler() *Scheduler {
	return &Scheduler{reload: make(chan struct{}, 1), slots: make(chan struct{}, maxInvocations), last: time.Now()}
}

// Handle reads the triggers again when the API tells that one of them changed.
func (s *Scheduler) Handle(ctx context.Context, msg pubsub.Message) {
	ctx, span := obs.Span(ctx, "faas-scheduler", "asyncworker", "")
	defer span.End()
	scheduleCounter.Inc(ctx, "asyncworker", "")
	payload, err := pubsub.Default().Decode(msg)
	if err != nil {
		logger.Errorf(ctx, "[scheduler][handle] the message can't be decoded: %v", err)
		return
	}
	if payload == nil {
		logger.Debugf(ctx, "[scheduler][handle] payload is none")
		return
	}
	logger.Infof(ctx, "[scheduler][handle] there's a change on the crons: %s, reset everything from database", py.Str(payload))
	s.Reload()
}

// Reload asks for the triggers to be read again.
func (s *Scheduler) Reload() {
	select {
	case s.reload <- struct{}{}:
	default: // already asked
	}
}

// Run invokes the functions on time until the context is over. The triggers are also read
// every SleepTime, in case a message was lost; those which are known are kept while the
// API is unavailable.
func (s *Scheduler) Run(ctx context.Context) {
	defer s.wg.Wait()
	type loaded struct {
		jobs []*job
		err  error
	}
	results := make(chan loaded, 1)
	read, loading, retry := time.Now(), false, firstRetry
	for {
		now := time.Now()
		if !loading && !now.Before(read) {
			loading = true
			go func() {
				jobs, err := s.load(ctx)
				results <- loaded{jobs, err}
			}()
		}
		s.fire(ctx, now)
		wake := now.Add(time.Minute)
		if !loading && read.Before(wake) {
			wake = read
		}
		for _, j := range s.jobs {
			if j.next.Before(wake) {
				wake = j.next
			}
		}
		timer := time.NewTimer(time.Until(wake))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-s.reload:
			if loading {
				// what is being read may be older than the change
				s.Reload()
				select {
				case <-ctx.Done():
				case <-time.After(100 * time.Millisecond):
				}
			}
			read = time.Now()
		case r := <-results:
			loading = false
			if r.err != nil {
				logger.Errorf(ctx, "[scheduler][init_triggered_functions] %v", r.err)
				read, retry = time.Now().Add(retry), min(2*retry, lastRetry)
				break
			}
			read, retry = time.Now().Add(max(SleepTime, time.Minute)), firstRetry
			s.replace(r.jobs)
		}
		timer.Stop()
	}
}

// replace takes the new jobs. Their next runs are computed from the last time the due ones
// were fired: a run of this very moment isn't lost.
func (s *Scheduler) replace(jobs []*job) {
	from := s.last
	if limit := time.Now().Add(-misfire); from.Before(limit) {
		from = limit
	}
	s.jobs = s.jobs[:0]
	for _, j := range jobs {
		if j.cron != nil {
			// Next is the first minute strictly after its argument
			j.next = j.cron.Next(from)
		} else if j.next.Before(from) {
			continue
		}
		if !j.next.IsZero() {
			s.jobs = append(s.jobs, j)
		}
	}
}

func (s *Scheduler) fire(ctx context.Context, now time.Time) {
	kept := s.jobs[:0]
	for _, j := range s.jobs {
		for !j.next.IsZero() && !j.next.After(now) {
			if late := now.Sub(j.next); late > misfire {
				logger.Warnf(ctx, "[scheduler] run of the trigger %s missed by %s", py.Str(j.trigger["id"]), late)
			} else {
				s.invoke(ctx, j.trigger)
			}
			if j.cron == nil {
				j.next = time.Time{}
			} else if now.Sub(j.next) > time.Hour {
				// the machine was suspended
				j.next = j.cron.Next(now.Add(-misfire))
			} else {
				j.next = j.cron.Next(j.next)
			}
		}
		if !j.next.IsZero() {
			kept = append(kept, j)
		}
	}
	s.jobs, s.last = kept, now
}

func (s *Scheduler) invoke(ctx context.Context, trigger py.Dict) {
	ctx = context.WithoutCancel(ctx)
	s.wg.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Errorf(ctx, "[scheduler][invoke_function] panic: %v\n%s", r, debug.Stack())
			}
		}()
		s.slots <- struct{}{}
		defer func() { <-s.slots }()
		logger.Debugf(ctx, "[scheduler][invoke_function] invoke trigger: %s, invocation_endpoint = %s/v1/faas/invocation", py.Str(trigger), APIURL)
		content := py.AsDict(trigger["content"])
		code, body, err := callAPI(ctx, http.MethodPost, "/v1/faas/invocation", py.Dict{"content": py.Dict{
			"invoker_id": py.AsDict(trigger["owner"])["id"], "function_id": content["function_id"], "args": content["args"],
		}})
		if err != nil {
			logger.Errorf(ctx, "[scheduler][invoke_function] the trigger %s failed: %v", py.Str(trigger["id"]), err)
		} else if code >= http.StatusBadRequest {
			logger.Errorf(ctx, "[scheduler][invoke_function] the trigger %s was refused: code = %d, body = %s", py.Str(trigger["id"]), code, body)
		}
	})
}

// load reads all the triggers.
func (s *Scheduler) load(ctx context.Context) (jobs []*job, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	for start := 0; ; {
		logger.Debugf(ctx, "[scheduler][init_triggered_functions] trigger_endpoint = %s/v1/admin/faas/triggers", APIURL)
		code, body, err := callAPI(ctx, http.MethodGet, fmt.Sprintf("/v1/admin/faas/triggers?start_index=%d&max_results=%d", start, MaxResults), nil)
		if err != nil {
			return nil, err
		}
		if code != http.StatusOK {
			return nil, fmt.Errorf("triggers api respond an error, r.code = %d, r.body = %s", code, body)
		}
		v, err := py.Decode(body)
		if err != nil {
			return nil, err
		}
		page := py.AsList(py.AsDict(v)["results"])
		if len(page) == 0 {
			logger.Debugf(ctx, "[scheduler][init_triggered_functions] no more triggers found...")
			return jobs, nil
		}
		for _, t := range page {
			if j := newJob(ctx, py.AsDict(t)); j != nil {
				jobs = append(jobs, j)
			}
		}
		start += len(page)
	}
}

// newJob is nil for a trigger which can't run.
func newJob(ctx context.Context, trigger py.Dict) *job {
	content := py.AsDict(trigger["content"])
	ignored := func(where, why string) *job {
		logger.Warnf(ctx, "[scheduler][%s] %s, ignoring trigger = %s", where, why, py.Str(trigger))
		return nil
	}
	if py.IsEmptyKey(content, "name") || py.IsEmptyKey(content, "function_id") {
		return ignored("init_triggered_functions", "missing some mandatory fields")
	}
	if _, ok := content["args"]; !ok {
		return ignored("init_triggered_functions", "missing args mandatory fields")
	}
	switch trigger["kind"] {
	case "cron":
		if py.IsEmptyKey(content, "cron_expr") {
			return ignored("reinit_crontabs", "missing cron_expr field")
		}
		c, err := ParseCron(py.Str(content["cron_expr"]))
		if err != nil {
			return ignored("reinit_crontabs", err.Error())
		}
		logger.Debugf(ctx, "[scheduler][reinit_crontabs] add this cron: name = %s, cron_expr = %s", py.Str(content["name"]), py.Str(content["cron_expr"]))
		return &job{trigger: trigger, cron: c}
	case "schedule":
		if py.IsEmptyKey(content, "execution_time") {
			return ignored("invoke_scheduled_functions", "missing execution_time field")
		}
		at, ok := ExecutionTime(py.Str(content["execution_time"]), time.Now())
		if !ok {
			return ignored("invoke_scheduled_functions", "invalid execution_time field")
		}
		if !at.Before(time.Now().Truncate(time.Second)) {
			logger.Debugf(ctx, "[scheduler][invoke_scheduled_functions] Scheduling function for trigger: %s", py.Str(trigger))
			return &job{trigger: trigger, next: at}
		}
	}
	return nil
}
