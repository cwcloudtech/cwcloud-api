package faas

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"cwcloud-api/internal/adapters/pubsub"
	"cwcloud-api/internal/db"
	shared "cwcloud-api/internal/faas"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

func getAllKinds(*web.Ctx) web.Response {
	return done(http.StatusOK, py.KV{K: "kinds", V: shared.TriggerKinds})
}

// tellScheduler sends the change to the schedulers.
func tellScheduler(c *web.Ctx, action string, trigger py.Dict) error {
	msg := py.Dict{"action": action}
	if trigger != nil {
		msg["trigger"] = trigger
	}
	return pubsub.Default().Publish(c.Context(), shared.TriggersGroup, shared.TriggersChannel, msg)
}

// checkKind validates the kind, put in lower case, and the cron expression.
func checkKind(c *web.Ctx, p, content py.Dict) *web.Response {
	if !shared.IsTriggerKind(p["kind"]) {
		return refused(c, http.StatusBadRequest, fmt.Sprintf("Trigger kind '%s' is not supported", py.Str(p["kind"])), "faas_trigger_kind_not_supported")
	}
	p["kind"] = strings.ToLower(py.AsStr(p["kind"]))
	if p["kind"] == "cron" && (py.IsEmpty(content["cron_expr"]) || !shared.ValidCron(py.AsStr(content["cron_expr"]))) {
		return refused(c, http.StatusBadRequest, "The cron expr is invalid", "cron_expr_invalid")
	}
	return nil
}

func triggeredFunction(c *web.Ctx, content py.Dict, shown string) (*models.FunctionEntity, *web.Response) {
	f, err := byID[models.FunctionEntity](c.Context(), content["function_id"])
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if f == nil {
		return nil, unknownFunction(c, shown)
	}
	return f, nil
}

func createTrigger(c *web.Ctx) web.Response {
	p := c.Payload()
	content := py.AsDict(p["content"])
	if r := checkKind(c, p, content); r != nil {
		return *r
	}
	if p["kind"] == "schedule" {
		at := content["execution_time"]
		if py.IsEmpty(at) {
			return *refused(c, http.StatusBadRequest, "The execution time is mandatory", "faas_execution_time_mandatory")
		}
		if _, ok := shared.ExecutionTime(py.Str(at), time.Now()); !ok {
			return *refused(c, http.StatusBadRequest, "The execution time is not a valid ISO date", "faas_execution_time_invalid")
		}
	}
	f, r := triggeredFunction(c, content, builtinID)
	if r != nil {
		return *r
	}
	if !f.IsPublic && !isOwner(c.User, f.OwnerID) {
		return *refused(c, http.StatusForbidden, "You have no right to create a trigger on this function", "faas_not_granted")
	}
	if r := wrongNumber(c, f, py.AsList(content["args"])); r != nil {
		return *r
	}
	t := &models.TriggerEntity{OwnerID: ownerOf(c, p), Kind: py.AsStr(p["kind"]), Content: models.JSON{V: content}, CreatedAt: models.Now(), UpdatedAt: models.Now()}
	if err := db.Insert(c.Context(), t); err != nil {
		return c.Err(err)
	}
	if err := tellScheduler(c, "add", py.Dict{"id": t.ID, "created_at": t.CreatedAt.String(), "updated_at": t.UpdatedAt.String()}); err != nil {
		return c.Err(err)
	}
	return done(http.StatusCreated, py.KV{K: "id", V: t.ID}, py.KV{K: "created_at", V: t.CreatedAt}, py.KV{K: "updated_at", V: t.UpdatedAt})
}

// trigger is one of the caller, any of them for an administrator.
func trigger(c *web.Ctx) (*models.TriggerEntity, *web.Response) {
	id := c.Str("id")
	t, err := byID[models.TriggerEntity](c.Context(), id)
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if t == nil || !isOwner(c.User, t.OwnerID) {
		return nil, refused(c, http.StatusNotFound, fmt.Sprintf("Resource '%s' not found", id), "faas_not_found_trigger")
	}
	return t, nil
}

func updateTrigger(c *web.Ctx) web.Response {
	id, p := c.Str("id"), c.Payload()
	content := py.AsDict(p["content"])
	t, r := trigger(c)
	if r != nil {
		return *r
	}
	if r := checkKind(c, p, content); r != nil {
		return *r
	}
	f, r := triggeredFunction(c, content, id)
	if r != nil {
		return *r
	}
	if r := wrongNumber(c, f, py.AsList(content["args"])); r != nil {
		return *r
	}
	owner, r := ownerFrom(c, p, "owner_username", "owner_id", &t.OwnerID)
	if r != nil {
		return *r
	}
	now := models.Now()
	_, err := db.Update[models.TriggerEntity](c.Context(), py.Dict{"owner_id": *owner, "kind": p["kind"], "content": models.JSON{V: content}, "updated_at": now}, "WHERE id = $1", t.ID)
	if err != nil {
		return c.Err(err)
	}
	if err := tellScheduler(c, "override", py.Dict{"id": id, "updated_at": now.String()}); err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK, py.KV{K: "id", V: id}, py.KV{K: "updated_at", V: now})
}

func findTriggerById(c *web.Ctx) web.Response {
	t, r := trigger(c)
	if r != nil {
		return *r
	}
	return web.Entity(t)
}

func findOwnerByTriggerId(c *web.Ctx) web.Response {
	t, r := trigger(c)
	if r != nil {
		return *r
	}
	return ownerAnswer(c, &t.OwnerID)
}

func deleteTriggerById(c *web.Ctx) web.Response {
	t, r := trigger(c)
	if r != nil && r.Status != http.StatusNotFound {
		return *r
	}
	if r == nil {
		if _, err := db.Delete[models.TriggerEntity](c.Context(), "WHERE id = $1", t.ID); err != nil {
			return c.Err(err)
		}
	}
	if err := tellScheduler(c, "delete", py.Dict{"id": c.Str("id")}); err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK)
}

func deleteAllTriggers(c *web.Ctx) web.Response {
	if _, err := db.Delete[models.TriggerEntity](c.Context(), "WHERE owner_id = $1", c.User.ID); err != nil {
		return c.Err(err)
	}
	if err := tellScheduler(c, "clear", nil); err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK)
}

// triggers are those of the owner, or of everyone without owner.
func triggers(c *web.Ctx, owner *int64) ([]*models.TriggerEntity, error) {
	var kind *string
	if k := c.OptStr("kind"); py.IsNotEmpty(k) {
		kind = py.Ptr(strings.ToLower(*k))
	}
	return db.List[models.TriggerEntity](c.Context(), "WHERE ($3::int IS NULL OR owner_id = $3) AND ($4::text IS NULL OR kind = $4)"+latestFirst,
		c.Int("start_index"), c.Int("max_results"), owner, kind)
}

func findMyTriggers(c *web.Ctx) web.Response {
	l, err := triggers(c, &c.User.ID)
	if err != nil {
		return c.Err(err)
	}
	return page(c, columns(l))
}

func findAllTriggers(c *web.Ctx) web.Response {
	l, err := triggers(c, nil)
	if err != nil {
		return c.Err(err)
	}
	ids := make([]int64, len(l))
	for i, t := range l {
		ids[i] = t.OwnerID
	}
	names, err := emails(c.Context(), ids)
	if err != nil {
		return c.Err(err)
	}
	out := make([]any, 0, len(l))
	for _, t := range l {
		out = append(out, py.Dict{
			"id": t.ID, "kind": t.Kind, "content": t.Content, "created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
			"owner": py.Dict{"id": t.OwnerID, "username": names[t.OwnerID]},
		})
	}
	return page(c, out)
}
