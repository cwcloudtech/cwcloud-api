package monitor

import (
	"context"
	"maps"
	"strconv"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
)

func set(ctx context.Context, name, description string, value any, labels obs.Labels, extra obs.Labels) {
	l := maps.Clone(labels)
	maps.Copy(l, extra)
	obs.NewGauge(name, description, obs.SortedKeys(l)...).Set(ctx, value, l)
}

// usage exposes the total, used, free and percent values of a resource.
func usage(ctx context.Context, name, node string, values any, labels obs.Labels) {
	if py.IsEmpty(values) {
		return
	}
	d := py.AsDict(values)
	for _, k := range []string{"total", "used", "free", "percent"} {
		v, ok := d[k]
		if !ok {
			v = 0
		}
		set(ctx, "imalive_"+name+"_"+k, "imalive "+name+" "+k, v, labels,
			obs.Labels{"name": py.SanitizeMetricName("imalive_" + name + "_" + node + "_" + k), "kind": name})
	}
}

// Ingest exposes what an imalive agent sends: the result of a check and the resources
// of its machine.
func Ingest(ctx context.Context, payload py.Dict, userID int64) {
	node := py.Str(py.GetOrElse(payload, "name", ""))
	user := strconv.FormatInt(userID, 10)
	if py.IsNotEmptyKey(payload, "monitor") {
		m := py.AsDict(payload["monitor"])
		key := py.SanitizeMetricName(py.Str(py.GetOrElse(m, "name", "monitor_"+node)))
		labels := obs.Labels{
			"name": key, "family": py.Str(py.GetOrElse(m, "family", key)), "env": config.AppEnv, "source": py.SanitizeMetricName(node),
			"url": py.Str(py.GetOrElse(m, "url", config.Domain)), "type": py.Str(py.GetOrElse(m, "type", "unknown")),
			"version": config.AppVersion, "user": user,
		}
		result := 0
		if py.GetOrElse(payload, "status", "ko") == "ok" {
			result = 1
		}
		set(ctx, "imalive_"+key+"_result", "imalive "+key+" result", result, labels, obs.Labels{"kind": "result"})
		set(ctx, "imalive_"+key+"_duration", "imalive "+key+" duration", py.GetOrElse(payload, "duration", 0), labels, obs.Labels{"kind": "duration"})
	}
	labels := obs.Labels{"env": config.AppEnv, "source": py.SanitizeMetricName(node), "version": config.AppVersion, "user": user}
	usage(ctx, "disk", node, payload["disk_usage"], labels)
	usage(ctx, "ram", node, payload["virtual_memory"], labels)
	usage(ctx, "swap", node, payload["swap_memory"], labels)
	if all := py.AsDict(py.AsDict(payload["cpu"])["percent"])["all"]; py.IsNotEmpty(all) {
		set(ctx, "imalive_cpu_all", "imalive cpu percent all", all, labels,
			obs.Labels{"name": py.SanitizeMetricName("imalive_cpu_all_" + node), "kind": "cpu"})
	}
}
