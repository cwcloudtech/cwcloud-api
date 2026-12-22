package tracker

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// The rules of uap-core (ua-parser-builtins 202610), in order: the pattern then the
// replacements of the family and, for the systems, of the version.
//
//go:embed useragents.json.gz
var rulesFile []byte

type rule struct {
	pattern *regexp.Regexp
	fields  []string
}

type rules struct{ browsers, systems, devices []rule }

var loadRules = sync.OnceValue(func() rules {
	var raw struct{ Browsers, Systems, Devices [][]string }
	z, err := gzip.NewReader(bytes.NewReader(rulesFile))
	if err == nil {
		err = json.NewDecoder(z).Decode(&raw)
	}
	if err != nil {
		logger.Errorf(cid.Background(), "[tracker] the rules of the user agents can't be read: %v", err)
	}
	compile := func(l [][]string) []rule {
		out := make([]rule, len(l))
		for i, r := range l {
			out[i] = rule{regexp.MustCompile(r[0]), r[1:]}
		}
		return out
	}
	return rules{compile(raw.Browsers), compile(raw.Systems), compile(raw.Devices)}
})

var group = regexp.MustCompile(`\$\d`)

// find is the first rule which matches, with its groups replaced.
func find(l []rule, ua string) []string {
	for _, r := range l {
		m := r.pattern.FindStringSubmatch(ua)
		if m == nil {
			continue
		}
		out := make([]string, len(r.fields))
		for i, f := range r.fields {
			out[i] = strings.TrimSpace(group.ReplaceAllStringFunc(f, func(g string) string {
				if n := int(g[1] - '0'); n > 0 && n < len(m) {
					return m[n]
				}
				return ""
			}))
		}
		return out
	}
	return []string{"Other"}
}

var (
	mobileDevices  = []string{"iPhone", "iPod", "Generic Smartphone", "Generic Feature Phone", "PlayStation Vita", "iOS-Device"}
	mobileSystems  = []string{"Windows Phone", "Windows Phone OS", "Symbian OS", "Bada", "Windows CE", "Windows Mobile", "Maemo"}
	mobileBrowsers = []string{"IE Mobile", "Opera Mobile", "Opera Mini", "Chrome Mobile", "Chrome Mobile WebView", "Chrome Mobile iOS"}
	tabletDevices  = []string{"iPad", "BlackBerry Playbook", "Blackberry Playbook", "Kindle", "Kindle Fire", "Kindle Fire HD", "Galaxy Tab", "Xoom", "Dell Streak"}
	pcSystems      = []string{"Windows 95", "Windows 98", "Solaris"}
)

// deviceType is the logic of the python-user-agents library.
func deviceType(ua, browser, device string, system []string) string {
	has := func(s string) bool { return strings.Contains(ua, s) }
	os := system[0]
	version := strings.Join(slices.DeleteFunc(slices.Clone(system[1:]), func(s string) bool { return s == "" }), ".")
	tablet := slices.Contains(tabletDevices, device) ||
		(os == "Android" && !has("Mobile Safari") && browser != "Firefox Mobile") ||
		(os == "Windows" && strings.HasPrefix(version, "RT")) ||
		(os == "Firefox OS" && !strings.Contains(browser, "Mobile"))
	mobile := slices.Contains(mobileDevices, device) || slices.Contains(mobileBrowsers, browser) ||
		((os == "Android" || os == "Firefox OS") && !tablet) ||
		(os == "BlackBerry OS" && device != "Blackberry Playbook") || slices.Contains(mobileSystems, os) ||
		has("J2ME") || has("MIDP") || has("iPhone;") || has("Googlebot-Mobile") ||
		(device == "Spider" && strings.Contains(browser, "Mobile")) || (has("NokiaBrowser") && has("Mobile"))
	pc := has("Windows NT") || slices.Contains(pcSystems, os) || (os == "Windows" && version == "ME") || (os == "Mac OS X" && !has("Silk")) ||
		(!has("Maemo") && (strings.Contains(os, "Chrome OS") || (has("Linux") && has("X11"))))
	switch {
	case mobile:
		return "mobile"
	case tablet:
		return "tablet"
	case pc:
		return "computer"
	case device == "Spider":
		return "bot"
	}
	return unknown
}

var (
	suffixedBrowser = regexp.MustCompile(`.* internet`)
	mobileBrowser   = regexp.MustCompile(`mobile .*`)
)

// Agent is the device, os, browser and details (brand and type) of an user agent.
func Agent(ua string) py.Dict {
	brand, kind := unknown, unknown
	if py.IsEmpty(ua) {
		return py.Dict{"device": unknown, "os": unknown, "browser": unknown, "details": py.Dict{"brand": brand, "type": kind}}
	}
	// a thousand patterns are costly on a very long value
	if len(ua) > 2048 {
		ua = strings.ToValidUTF8(ua[:2048], "")
	}
	r := loadRules()
	browser, system, model := find(r.browsers, ua)[0], find(r.systems, ua), find(r.devices, ua)[0]
	device := deviceType(ua, browser, model, system)

	low, family, os := strings.ToLower(ua), strings.ToLower(system[0]), unknown
	switch {
	case strings.Contains(family, "windows"):
		os = "windows"
	case strings.Contains(family, "linux"):
		os = "linux"
	case strings.Contains(family, "mac"):
		os, brand, kind = "macos", "apple", "macos"
	case strings.Contains(low, "linux"):
		os = "linux"
	case strings.Contains(low, "mac os"):
		os = "macos"
	}
	switch {
	case strings.Contains(low, "iphone"):
		brand, kind, os = "apple", "iphone", "ios"
	case strings.Contains(low, "samsung"):
		brand = "samsung"
		if device == "mobile" {
			kind = "android"
		}
	case strings.Contains(low, "huwei"), strings.Contains(low, "honor"):
		brand = "huwei"
		if device == "mobile" {
			kind = "android"
		}
	}
	if strings.Contains(low, "smart-tv") {
		device, kind = "smarttv", "smarttv"
	}

	browser = strings.ToLower(browser)
	words := py.Split(browser)
	switch {
	case browser == "other":
		browser = unknown
	case suffixedBrowser.MatchString(browser) && len(words) > 0:
		browser = words[0]
	case mobileBrowser.MatchString(browser) && len(words) > 1:
		browser = words[1]
	}
	return py.Dict{"device": device, "os": os, "browser": browser, "details": py.Dict{"brand": brand, "type": kind}}
}
