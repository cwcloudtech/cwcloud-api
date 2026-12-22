// Package infra creates, updates and removes the cloud resources of the users: the
// instances with their playbooks, the buckets and the registries. It's shared by the
// routes of the users and of the administrators.
package infra

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

const maxRetry = 3

// waitTime is a variable for the tests.
var waitTime = 2 * time.Second

// NoID is an id which no row has.
const NoID int64 = -1

// ParseID reads the id of a path. ok is false when it isn't numeric; the numeric
// values which can't be an id (1.5, too big) are NoID: nothing is found.
func ParseID(v string) (id int64, ok bool) {
	if !py.IsNumeric(v) {
		return NoID, false
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id > math.MaxInt32 {
		return NoID, true
	}
	return id, true
}

// Go runs what goes on after the answer. A failure is only logged.
func Go(ctx context.Context, name string, fn func(ctx context.Context) error) {
	ctx = cid.Detach(ctx)
	go func() {
		defer func() {
			if e := recover(); e != nil {
				logger.Errorf(ctx, "[%s] unexpected panic: %v", name, e)
				logger.Quiet(ctx, logger.ERROR, string(debug.Stack()))
			}
		}()
		if err := fn(ctx); err != nil {
			logger.Errorf(ctx, "[%s] unexpected error: %v", name, err)
		}
	}()
}

// retry calls fn up to maxRetry times, waiting longer and longer.
func retry(ctx context.Context, name, details string, fn func() error) {
	for i := range maxRetry {
		if i > 0 {
			wait := waitTime * time.Duration(i)
			logger.Debugf(ctx, "[%s] waiting: %s, wait = %v", name, details, wait.Seconds())
			time.Sleep(wait)
		}
		err := fn()
		if err == nil {
			return
		}
		logger.Warnf(ctx, "[%s] trying again because of this error: %s, error = %v", name, details, err)
	}
	logger.Warnf(ctx, "[%s] max retries has been reached : retry = %d, %s", name, maxRetry, details)
}

var subdomain = regexp.MustCompile(`^[a-zA-Z0-9\-]+$`)

// IsSubdomain tells whether the name can be a part of a domain name.
func IsSubdomain(name string) bool { return subdomain.MatchString(name) }

// CheckName refuses the names which can't be the one of a resource.
func CheckName(name string) error {
	if strings.ContainsAny(name, " !\"#$%&'()*+,./:;<=>?@[]^_`{|}~") {
		return errs.New(400, "name_contains_invalid_characters", "name contains invalid caracters")
	}
	if len([]rune(name)) > 50 {
		return errs.New(400, "name_is_long", "name is too long")
	}
	return nil
}

// OSImage is the image of the instances of a zone, "" when it isn't configured.
func OSImage(region, zone string) (string, error) {
	c, err := config.Cloud()
	if err != nil {
		return "", err
	}
	images, ok := c["images"]
	if !ok {
		return "", fmt.Errorf("'images'")
	}
	for _, i := range py.AsList(images) {
		if v, ok := py.AsDict(i)[region+"-"+zone]; ok {
			return py.Str(v), nil
		}
	}
	return "", nil
}

// Owner is the user of a resource, nil when there's none anymore.
func Owner(ctx context.Context, userID *int64) (*models.User, error) {
	if userID == nil {
		return nil, nil
	}
	return db.First[models.User](ctx, "WHERE id = $1", *userID)
}

// text is a value of a driver for a nullable column.
func text(v any) *string {
	if v = py.Deref(v); v == nil {
		return nil
	}
	return py.Ptr(py.Str(v))
}

// set updates some columns of a row.
func set[T db.Entity](ctx context.Context, id int64, values py.Dict) error {
	_, err := db.Update[T](ctx, values, "WHERE id = $1", id)
	return err
}
