package account

import (
	"strings"
	"testing"
	"time"

	"cwcloud-api/internal/web"
)

func TestWebCliKeyExpires(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		made    time.Time
		expired bool
	}{
		{now, false},
		{now.Add(time.Minute - webCliKeyTTL), false},
		{now.Add(-time.Minute - webCliKeyTTL), true},
	} {
		// whatever the time zone of the API
		for _, zone := range []*time.Location{time.UTC, time.FixedZone("east", 5*3600), time.FixedZone("west", -5*3600)} {
			k := newWebCliKey(1, c.made.In(zone))
			if !strings.HasPrefix(*k.Name, webCliKeyPrefix) {
				t.Errorf("name %q", *k.Name)
			}
			if expired, err := web.IsExpired(*k.ExpirationDate); expired != c.expired || err != nil {
				t.Errorf("%s: expired %v %v", *k.ExpirationDate, expired, err)
			}
		}
	}
}
