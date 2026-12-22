package faas

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/py"
)

var apiClient = &http.Client{Timeout: time.Duration(config.HTTPTimeout) * time.Second}

const maxAnswer = 256 << 20

// callAPI calls the API as the workers do, with FAAS_API_TOKEN. The path starts with /v1.
func callAPI(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		b, err := py.Dumps(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader([]byte(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, APIURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if py.IsNotEmpty(APIToken) {
		req.Header.Set("X-Auth-Token", APIToken)
	}
	res, err := apiClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	return res.StatusCode, b, err
}
