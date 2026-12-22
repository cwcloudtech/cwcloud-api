package drivers

import "context"

type cloudInitKey struct{}

// WithCloudInit carries the rendered cloud-init script of the machine to create, so
// that concurrent creations never share a file.
func WithCloudInit(ctx context.Context, script string) context.Context {
	return context.WithValue(ctx, cloudInitKey{}, script)
}

// CloudInit is the script given to WithCloudInit, "" when there's none.
func CloudInit(ctx context.Context) string {
	s, _ := ctx.Value(cloudInitKey{}).(string)
	return s
}
