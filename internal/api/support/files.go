package support

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// upload calls store with the path of a temporary file which has that content.
func upload(name string, content []byte, store func(path string) py.Dict) (py.Dict, error) {
	dir, err := os.MkdirTemp("", "support")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return nil, err
	}
	return store(path), nil
}

// fetch reads an object with a download function of storage: a failed status tells the
// name of the file rather than the one of the temporary file.
func fetch(ctx context.Context, key, name string, download func(context.Context, string, string) py.Dict) ([]byte, py.Dict, error) {
	dir, err := os.MkdirTemp("", "support")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "object")
	status := download(ctx, key, path)
	if py.IsFalse(status["status"]) {
		status["error"] = strings.ReplaceAll(py.Str(status["error"]), path, name)
		return nil, status, nil
	}
	content, err := os.ReadFile(path) // #nosec G304 -- in the temporary directory made above
	return content, status, err
}

// storageFailure answers the failure of a storage function.
func storageFailure(c *web.Ctx, status py.Dict) web.Response {
	code, _ := py.Int(status["http_code"])
	if code == 0 {
		code = 500
	}
	return c.KO(int(code), py.Str(status["error"]), py.AsStr(status["i18n_code"]))
}
