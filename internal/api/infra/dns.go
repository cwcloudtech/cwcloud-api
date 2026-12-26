package infra

import (
	"context"
	"time"

	"github.com/google/uuid"

	"cwcloud-api/internal/adapters/cache"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

func getAllDnsZones(c *web.Ctx) web.Response {
	l, err := provider.AllDNSZones()
	return keyed(c, "zones", l, err)
}

func listDnsZones(c *web.Ctx) web.Response {
	ok, err := provider.Exists(c.Str("provider"))
	if err == nil && !ok {
		return c.KO(404, "provider does not exist", "provider_not_exist")
	}
	var l []any
	if err == nil {
		l, err = provider.DNSZones(c.Str("provider"))
	}
	if err != nil {
		logger.Errorf(c.Context(), "[admin_list_dns_zones] unexpected exception: %v", err)
		return exposed(c, err)
	}
	return keyed(c, "dns_zones", l, nil)
}

// withDNS answers what the driver of the provider returns.
func withDNS(c *web.Ctx, call func(d drivers.ProviderDriver) (any, error)) web.Response {
	ok, err := provider.Exists(c.Str("provider"))
	if err != nil {
		return exposed(c, err)
	}
	if !ok {
		return c.KO(404, "provider does not exist", "provider_not_exist")
	}
	d, err := provider.Driver(c.Str("provider"))
	if err != nil {
		return exposed(c, err)
	}
	r, err := call(d)
	if err != nil {
		return exposed(c, err)
	}
	if r == nil {
		return c.KO(405, "Not Implemented", "not_implemented")
	}
	return web.OK(r)
}

func listDnsRecords(c *web.Ctx) web.Response {
	return withDNS(c, func(d drivers.ProviderDriver) (any, error) {
		l, err := d.ListDNSRecords(c.Context())
		if err != nil || l == nil {
			return nil, err
		}
		return l, nil
	})
}

const (
	// dnsWait is how long the answer to a creation waits: a refusal is often immediate.
	dnsWait = time.Second
	// dnsTimeout is more than what the slowest provider needs.
	dnsTimeout = 15 * time.Minute
	// dnsJobTTL is how long the result of a creation can be read.
	dnsJobTTL = time.Hour
)

// The states of the creation of a DNS record.
const (
	dnsInProgress = "in_progress"
	dnsComplete   = "complete"
	dnsFailed     = "error"
)

type dnsResult struct {
	record any
	err    error
}

func dnsJobKey(provider, id string) string { return "dns_record_job_" + provider + "_" + id }

// createInBackground creates a record. Its job is returned instead of its result when it's
// still in progress after the given time.
func createInBackground(ctx context.Context, store cache.Adapter, provider string, asked py.Dict, wait time.Duration, create func(ctx context.Context) (any, error)) (job py.Dict, result dnsResult) {
	id := uuid.NewString()
	save := func(ctx context.Context, state string, err error) py.Dict {
		job := py.Dict{"job_id": id, "state": state}
		for k, v := range asked {
			job[k] = v
		}
		if err != nil {
			job["message"] = httpText(err)
		}
		s, err := py.Dumps(job)
		if err == nil {
			err = store.Put(ctx, dnsJobKey(provider, id), s, dnsJobTTL)
		}
		if err != nil {
			logger.Errorf(ctx, "[create_dns_record] the state of the job %s can't be saved: %v", id, err)
		}
		return job
	}
	job = save(ctx, dnsInProgress, nil)
	done := make(chan dnsResult, 1)
	infra.Go(ctx, "create_dns_record", func(ctx context.Context) error {
		r := dnsResult{err: errDNSInterrupted}
		// also after a panic
		defer func() {
			state := dnsComplete
			if r.err != nil {
				state = dnsFailed
			}
			save(ctx, state, r.err)
			done <- r
		}()
		limited, cancel := context.WithTimeout(ctx, dnsTimeout)
		defer cancel()
		r.record, r.err = create(limited)
		return r.err
	})
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-done:
		return nil, r
	case <-timer.C:
		return job, dnsResult{}
	}
}

var errDNSInterrupted = errs.New(500, "dns_record_interrupted", "the creation of the DNS record was interrupted")

func createDnsRecord(c *web.Ctx) web.Response {
	// the creations are also counted without any action, for the existing dashboards
	countAdmDns.Inc(c.Context(), "POST", "")
	p := c.Payload()
	name, zone, kind := py.AsStr(p["record_name"]), py.AsStr(p["dns_zone"]), py.AsStr(p["type"])
	var job py.Dict
	r := withDNS(c, func(d drivers.ProviderDriver) (any, error) {
		var res dnsResult
		job, res = createInBackground(c.Context(), cache.Default(), c.Str("provider"),
			py.Dict{"record": name, "zone": zone, "type": kind, "ttl": p["ttl"], "data": p["data"]}, dnsWait,
			func(ctx context.Context) (any, error) {
				return d.CreateCustomDNSRecord(ctx, name, zone, kind, p["ttl"], p["data"])
			})
		if job != nil {
			return job, nil
		}
		return res.record, res.err
	})
	if job != nil {
		r.Status = 202
	}
	return r
}

// getDnsRecordJob tells whether a record which was still being created is ready.
func getDnsRecordJob(c *web.Ctx) web.Response {
	s, err := cache.Default().Get(c.Context(), dnsJobKey(c.Str("provider"), c.Str("job_id")))
	if err != nil {
		return web.Fail(err)
	}
	if s == "" {
		return c.KO(404, "the job doesn't exist or is too old", "dns_job_not_found")
	}
	v, err := py.Decode([]byte(s))
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(v)
}

func deleteDnsRecord(c *web.Ctx) web.Response {
	p := c.Payload()
	return withDNS(c, func(d drivers.ProviderDriver) (any, error) {
		return d.DeleteDNSRecords(c.Context(), p["id"], py.AsStr(p["record_name"]), py.AsStr(p["dns_zone"]))
	})
}
