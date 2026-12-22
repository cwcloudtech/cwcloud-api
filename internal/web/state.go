package web

import (
	"context"
	"mime/multipart"
)

type fileHeader = multipart.FileHeader

func contextWithState(ctx context.Context) context.Context {
	return context.WithValue(ctx, stateKey{}, &state{})
}
