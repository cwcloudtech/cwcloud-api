package infra

import (
	"context"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// ownRegistry is the registry of the path if it belongs to the user, nil otherwise.
func ownRegistry(c *web.Ctx) (r *models.Registry, id int64, refused *web.Response) {
	if r := checkProvider(c); r != nil {
		return nil, 0, r
	}
	id, refused = numericID(c, "registryId", "Invalid registry id", "invalid_numeric_id")
	if refused != nil {
		return nil, 0, refused
	}
	r, err := db.First[models.Registry](c.Context(), inRegion+" AND id = $3 AND user_id = $4", c.Str("provider"), c.Str("region"), id, c.User.ID)
	if err != nil {
		return nil, 0, failed(c, err)
	}
	return r, id, nil
}

// reachableRegistry is the registry of the path if it belongs to the user or is shared with them.
func reachableRegistry(c *web.Ctx) (*models.Registry, *web.Response) {
	r, id, refused := ownRegistry(c)
	if refused != nil || r != nil {
		return r, refused
	}
	access, err := shared(c, "registry", id)
	if err != nil {
		return nil, failed(c, err)
	}
	if access != nil {
		if r, err = db.First[models.Registry](c.Context(), inRegion+" AND id = $3", c.Str("provider"), c.Str("region"), id); err != nil {
			return nil, failed(c, err)
		}
	}
	if r == nil {
		return nil, refuse(c, 404, "registry not found", "registry_not_found")
	}
	return r, nil
}

func getRegistryInfo(c *web.Ctx) web.Response {
	r, refused := reachableRegistry(c)
	if refused != nil {
		return *refused
	}
	return dumpedOne(c, r)
}

func dockerLogin(c *web.Ctx, r *models.Registry, refused *web.Response) web.Response {
	if refused != nil {
		return *refused
	}
	l, err := infra.RegistryLogin(c.Context(), r)
	if err != nil {
		return c.Err(err)
	}
	return web.OK(l)
}

func getRegistryLogin(c *web.Ctx) web.Response {
	r, refused := reachableRegistry(c)
	return dockerLogin(c, r, refused)
}

func getRegistryLoginById(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "registry not found", "")
	return dockerLogin(c, r, refused)
}

func deleteRegistry(c *web.Ctx) web.Response {
	r, _, refused := ownRegistry(c)
	if refused != nil {
		return *refused
	}
	if r == nil {
		return c.KO(404, "registry not found", "registry_not_found")
	}
	return removeRegistry(c, r, py.Val(c.User.Email))
}

func removeRegistry(c *web.Ctx, r *models.Registry, email string) web.Response {
	if _, err := db.Update[models.Registry](c.Context(), py.Dict{"status": "deleted"}, "WHERE id = $1", r.ID); err != nil {
		return web.Fail(err)
	}
	if email == "" {
		return c.KO(404, "user doesn't exists anymore", "user_not_found")
	}
	infra.DeleteRegistry(c.Context(), r, email)
	return done(200, "registry successfully deleted", "registry_deleted")
}

func patchRegistryData(c *web.Ctx) web.Response {
	r, _, refused := ownRegistry(c)
	if refused != nil {
		return *refused
	}
	if r == nil {
		return c.KO(404, "registry not found", "registry_not_found")
	}
	if err := infra.RenewRegistryCredentials(c.Context(), r); err != nil {
		return c.Err(err)
	}
	return done(200, "registry successfully updated", "registry_deleted")
}

func registryGetAllRegistries(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	own, err := db.List[models.Registry](c.Context(), inRegion+" AND user_id = $3", c.Str("provider"), c.Str("region"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	others, err := db.List[models.Registry](c.Context(), inRegion+
		" AND id IN (SELECT object_id FROM access WHERE user_id = $3 AND object_type = 'registry')", c.Str("provider"), c.Str("region"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	return dumped(c, append(own, others...))
}

func addRegistry(c *web.Ctx) web.Response {
	payload := c.Payload()
	name, email, kind := py.AsStr(payload["name"]), py.AsStr(payload["email"]), py.AsStr(payload["type"])
	p, region := c.Str("provider"), c.Str("region")
	if r := checkProvider(c); r != nil {
		return *r
	}
	if r := checkSupport(c, drivers.RegistrySupport); r != nil {
		return *r
	}
	if py.IsEmpty(name) {
		return c.KO(400, "please provide registry name", "provide_registry_name")
	}
	if py.IsEmpty(email) {
		return c.KO(400, "please provide an email", "provide_email")
	}
	types, err := provider.Infos(p, "registry_types")
	if err != nil {
		return c.Err(err)
	}
	if l := py.AsList(types); len(l) > 0 {
		if py.IsEmpty(kind) {
			kind = py.Str(l[0])
		} else if !contains(types, kind) {
			return c.KO(400, "registry type does not exist", "registry_type_not_exist")
		}
	}
	regions, err := provider.Infos(p, "registry_available_regions")
	if err != nil {
		return c.Err(err)
	}
	if !contains(regions, region) {
		return c.KO(400, "region does not exist", "region_not_exist")
	}
	user, err := web.UserByEmail(c.Context(), email)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return c.KO(404, "user not found", "user_not_found")
	}
	if err := infra.CheckName(name); err != nil {
		return c.Err(err)
	}
	hash, hashedName := util.HashedName(name)
	r := &models.Registry{
		Hash: &hash, Name: &name, Type: &kind, Region: &region, Provider: &p, UserID: &user.ID,
		Status: py.Ptr("starting"), CreatedAt: py.Ptr(py.NowISO()),
	}
	if err := db.Insert(c.Context(), r); err != nil {
		return broken(c, "admin_add_registry", err)
	}
	created := *r
	infra.Go(c.Context(), "create_registry", func(ctx context.Context) error {
		return infra.CreateRegistry(ctx, &created, py.Val(user.Email), hashedName)
	})
	return dumpedOne(c, r)
}

// anyRegistry is the registry of an endpoint of the administrators.
func anyRegistry(c *web.Ctx, missing, invalid string) (*models.Registry, *web.Response) {
	id, refused := numericID(c, "registry_id", "Invalid registry id", invalid)
	if refused != nil {
		return nil, refused
	}
	r, err := db.First[models.Registry](c.Context(), "WHERE id = $1 AND status != 'deleted'", id)
	if err != nil {
		return nil, failed(c, err)
	}
	if r == nil {
		return nil, refuse(c, 404, missing, "registry_not_found")
	}
	return r, nil
}

func getRegistryById(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "registry not found", "")
	if refused != nil {
		return *refused
	}
	return withOwner(c, r, r.UserID)
}

func deleteRegistryById(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "registry not found", "")
	if refused != nil {
		return *refused
	}
	user, err := infra.Owner(c.Context(), r.UserID)
	if err != nil {
		return web.Fail(err)
	}
	return removeRegistry(c, r, py.Val(py.Val(user).Email))
}

func updateRegistryById(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "registry not found", "invalid_registry_id")
	if refused != nil {
		return *refused
	}
	if py.IsTrue(c.Payload()["update_creds"]) {
		if err := infra.RenewRegistryCredentials(c.Context(), r); err != nil {
			return c.Err(err)
		}
	}
	if r := transfer[models.Registry](c, r.ID); r != nil {
		return *r
	}
	return done(200, "registry successfully updated", "registry_deleted")
}

func refreshRegistryById(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "Registry not found", "")
	if refused != nil {
		return *refused
	}
	if err := infra.RefreshRegistry(c.Context(), r, py.Val(c.User.Email)); err != nil {
		return c.Err(err)
	}
	return web.OK(py.Dict{"message": "done", "status": "ok"})
}

func adminRegistryGetAllRegistries(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	return list[models.Registry](c, inRegion, c.Str("provider"), c.Str("region"))
}

func getUserRegistries(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	return list[models.Registry](c, inRegion+" AND user_id = $3", c.Str("provider"), c.Str("region"), pathUser(c))
}
