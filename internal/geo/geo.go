// Package geo is the best-effort geolocation of a visitor IP: ip-api.com first,
// ipinfo.io as a silent fallback, nothing when both fail. It sends the IP to a third
// party, so GEO_ENRICH_ENABLED=false turns it off.
package geo

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"time"

	"cwcloud-api/internal/py"
)

var (
	enabled = py.EnvBool("GEO_ENRICH_ENABLED", true)
	client  = &http.Client{Timeout: 5 * time.Second}
	// not covered by the methods of netip
	reserved = prefixes("0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "100::/64", "2001:db8::/32", "2001::/23", "64:ff9b:1::/48")
)

func prefixes(l ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(l))
	for i, p := range l {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// IsPublic tells whether the IP is a global one.
func IsPublic(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	if a.IsPrivate() || a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// Locate is the geo info of a public IP, nil when it's disabled, private or unknown.
func Locate(ctx context.Context, ip string) py.Dict {
	if !enabled || !IsPublic(ip) {
		return nil
	}
	if g := ipapi(ctx, ip); g != nil {
		return g
	}
	return ipinfo(ctx, ip)
}

func get(ctx context.Context, u string) py.Dict {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil) // #nosec G704 -- a fixed host, and an address already parsed
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req) // #nosec G704
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	v, err := py.Decode(b)
	if err != nil {
		return nil
	}
	d, _ := v.(py.Dict)
	return d
}

func pick(source string, d py.Dict, fields ...[2]string) py.Dict {
	out := py.Dict{"source": source}
	for _, f := range fields {
		switch v := d[f[1]]; v {
		case nil, "", int64(0), 0.0:
		default:
			out[f[0]] = v
		}
	}
	return out
}

func ipapi(ctx context.Context, ip string) py.Dict {
	// the free tier is HTTP only
	d := get(ctx, "http://ip-api.com/json/"+url.PathEscape(ip)+"?fields=status,country,countryCode,regionName,city,zip,lat,lon,timezone,isp,org,as")
	if d["status"] != "success" {
		return nil
	}
	return pick("ip-api.com", d, [2]string{"country", "country"}, [2]string{"countryCode", "countryCode"}, [2]string{"region", "regionName"},
		[2]string{"city", "city"}, [2]string{"zip", "zip"}, [2]string{"timezone", "timezone"}, [2]string{"isp", "isp"},
		[2]string{"org", "org"}, [2]string{"asn", "as"}, [2]string{"lat", "lat"}, [2]string{"lon", "lon"})
}

func ipinfo(ctx context.Context, ip string) py.Dict {
	u := "https://ipinfo.io/" + url.PathEscape(ip) + "/json"
	if t := os.Getenv("IPINFO_TOKEN"); py.IsNotEmpty(t) {
		u += "?token=" + url.QueryEscape(t)
	}
	d := get(ctx, u)
	if d == nil || py.IsTrue(d["bogon"]) || (py.AsStr(d["country"]) == "" && py.AsStr(d["city"]) == "") {
		return nil
	}
	return pick("ipinfo.io", d, [2]string{"country", "country"}, [2]string{"countryCode", "country"}, [2]string{"region", "region"},
		[2]string{"city", "city"}, [2]string{"zip", "postal"}, [2]string{"timezone", "timezone"}, [2]string{"org", "org"}, [2]string{"loc", "loc"})
}
