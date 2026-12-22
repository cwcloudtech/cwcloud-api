// Package cid carries the correlation id of a request through its context.
package cid

import (
	"context"

	"github.com/google/uuid"
)

// Header is the request and response header holding the correlation id.
const Header = "x-cwcloud-cid"

type key struct{}

// With stores the correlation id in the context.
func With(ctx context.Context, id string) context.Context { return context.WithValue(ctx, key{}, id) }

// Get is the correlation id of the context, a new one when there's none.
func Get(ctx context.Context) string {
	if ctx != nil {
		if id, ok := ctx.Value(key{}).(string); ok && id != "" {
			return id
		}
	}
	return uuid.NewString()
}

// Background is a context for some work which isn't tied to a request, with its
// own correlation id.
func Background() context.Context { return With(context.Background(), uuid.NewString()) }

// Detach keeps the values of the context (correlation id, span) but neither its
// cancellation nor its deadline, for what goes on after the answer.
func Detach(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }
