// Package config holds the settings shared by the whole application: the common
// environment variables and the cloud_environments.yml file.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"cwcloud-api/internal/py"
)

var (
	// Domain is the URL of the web console.
	Domain = py.Env("DOMAIN", "http://localhost:3000")
	// AppVersion is the version shown in the documentation and the metrics.
	AppVersion = py.Env("APP_VERSION", "1.0")
	// AppEnv is the name of the environment (local, prod, ...).
	AppEnv = py.Env("APP_ENV", "local")
	// APIVersion is the prefix of the routes.
	APIVersion = py.Env("API_VERSION", "v1")
	// RootDir is where cloud_environments.yml, ansible_script.sh, ansible/ and
	// Pulumi.yaml are (/app in the images).
	RootDir = py.Env("CWCLOUD_ROOT_DIR", ".")
	// HTTPTimeout is the timeout, in seconds, of the calls to the third parties.
	HTTPTimeout = py.EnvInt("TIMEOUT", 60)
)

// APIURL is the public URL of this API.
func APIURL() string {
	if u := os.Getenv("API_URL"); py.IsNotEmpty(u) {
		return u
	}
	switch AppEnv {
	case "local":
		return "http://localhost:5000"
	case "prod":
		return "https://api.cwcloud"
	}
	return fmt.Sprintf("https://api.%s.cwcloud.tech", AppEnv)
}

// Path is a file of RootDir.
func Path(elem ...string) string { return filepath.Join(append([]string{RootDir}, elem...)...) }

// Cloud reads cloud_environments.yml. It's read again when the file changes, so
// that a mounted config map keeps being taken into account without a restart.
func Cloud() (py.Dict, error) {
	path := Path("cloud_environments.yml")
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	cloud.Lock()
	defer cloud.Unlock()
	if cloud.data == nil || cloud.mod != st.ModTime().UnixNano() || cloud.size != st.Size() {
		b, err := os.ReadFile(path) // #nosec G304 -- the configuration of the application
		if err != nil {
			return nil, err
		}
		data, err := ParseYAML(b)
		if err != nil {
			return nil, err
		}
		cloud.data, cloud.mod, cloud.size = b, st.ModTime().UnixNano(), st.Size()
		return py.AsDict(data), nil
	}
	// parsed again: the callers are free to change what they receive
	data, err := ParseYAML(cloud.data)
	return py.AsDict(data), err
}

var cloud struct {
	sync.Mutex
	data      []byte
	mod, size int64
}

// AdapterType is the name of the adapter configured for the key (emails, cache,
// payments, pubsub), "log" by default. Its case doesn't matter: Brevo is brevo.
func AdapterType(key string) string {
	c, err := Cloud()
	if err != nil {
		return "log"
	}
	return strings.ToLower(py.AsStr(py.GetOrElse(py.AsDict(c["adapters"]), key, "log")))
}
