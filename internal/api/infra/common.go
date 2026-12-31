package infra

import (
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// done is the usual success: {status: ok, message, i18n_code}.
func done(status int, message, i18n string) web.Response {
	return web.JSON(status, py.Dict{"status": "ok", "message": message, "i18n_code": i18n})
}

// refuse is c.KO for the checks which return nil when they pass.
func refuse(c *web.Ctx, status int, message, i18n string) *web.Response {
	return py.Ptr(c.KO(status, message, i18n))
}

// failed is c.Err for the same checks.
func failed(c *web.Ctx, err error) *web.Response { return py.Ptr(c.Err(err)) }

// checkProvider refuses the providers which aren't configured.
func checkProvider(c *web.Ctx) *web.Response {
	ok, err := provider.Exists(c.Str("provider"))
	if err != nil {
		return failed(c, err)
	}
	if !ok {
		return refuse(c, 404, "provider does not exist", "provider_not_exist")
	}
	return nil
}

// checkSupport refuses what the driver of the provider can't create.
func checkSupport(c *web.Ctx, support func(drivers.ProviderDriver) error) *web.Response {
	d, err := provider.Driver(c.Str("provider"))
	if err == nil {
		err = support(d)
	}
	if err != nil {
		return failed(c, err)
	}
	return nil
}

// numericID reads the id of the path. The message is the one of a value which isn't
// a number.
func numericID(c *web.Ctx, param, message, i18n string) (int64, *web.Response) {
	id, ok := infra.ParseID(c.Str(param))
	if !ok {
		return id, refuse(c, 400, message, i18n)
	}
	return id, nil
}

// pathUser is the user id of a path: any other value has no resource.
func pathUser(c *web.Ctx) int64 {
	id, _ := infra.ParseID(c.Str("user_id"))
	return id
}

// list answers the entities of a query.
func list[T db.Entity](c *web.Ctx, where string, args ...any) web.Response {
	l, err := db.List[T](c.Context(), where, args...)
	if err != nil {
		return web.Fail(err)
	}
	return dumped(c, l)
}

func dumped[T db.Entity](c *web.Ctx, l []*T) web.Response {
	out, err := db.AlchemyList(c.Context(), l)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(out)
}

func dumpedOne[T db.Entity](c *web.Ctx, e *T) web.Response {
	out, err := db.Alchemy(c.Context(), e)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(out)
}

// withOwner answers an entity with its user.
func withOwner[T db.Entity](c *web.Ctx, e *T, userID *int64) web.Response {
	out, err := db.Alchemy(c.Context(), e)
	if err != nil {
		return web.Fail(err)
	}
	user, err := infra.Owner(c.Context(), userID)
	if err != nil {
		return web.Fail(err)
	}
	owner, err := db.Alchemy(c.Context(), user)
	if err != nil {
		return web.Fail(err)
	}
	out["user"] = owner
	return web.OK(out)
}

// shared is the access given by its owner to a resource, nil when there's none.
func shared(c *web.Ctx, kind string, id int64) (*models.Access, error) {
	return db.First[models.Access](c.Context(), "WHERE user_id = $1 AND object_id = $2 AND object_type = $3", c.User.ID, id, kind)
}

// contains looks for a string of the configuration.
func contains(l any, value string) bool {
	for _, v := range py.AsList(l) {
		if v == value {
			return true
		}
	}
	return false
}
