package faas

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"

	"cwcloud-api/internal/adapters/pubsub"
	"cwcloud-api/internal/db"
	shared "cwcloud-api/internal/faas"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

var (
	maxRetrySync = py.EnvInt("MAX_RETRY_INVOKE_SYNC", 100)
	waitSync     = time.Duration(py.EnvInt("INVOKE_SYNC_WAIT_TIME", 1)) * time.Second
)

// builtinID is what the message of an unknown function has always shown on creation: the
// python builtin was formatted instead of the id. The updates show the id of the path.
const builtinID = "<built-in function id>"

func unknownFunction(c *web.Ctx, id string) *web.Response {
	return refused(c, http.StatusBadRequest, "Function '"+id+"' not found", "faas_not_found_function")
}

func unknownState(c *web.Ctx, state any) *web.Response {
	if shared.IsState(state) {
		return nil
	}
	return refused(c, http.StatusBadRequest, fmt.Sprintf("State '%s' is not known", py.Str(state)), "faas_state_not_known")
}

// invokedFunction is the function of an invocation.
func invokedFunction(c *web.Ctx, id any, shown string) (*models.FunctionEntity, *web.Response) {
	if !py.IsUUID(py.AsStr(id)) {
		return nil, refused(c, http.StatusBadRequest, fmt.Sprintf("Invalid function id '%s' is not a valid UUID", py.Str(id)), "faas_invalid_function_id")
	}
	f, err := byID[models.FunctionEntity](c.Context(), id)
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if f == nil {
		return nil, unknownFunction(c, shown)
	}
	return f, nil
}

func wrongNumber(c *web.Ctx, f *models.FunctionEntity, args []any) *web.Response {
	if len(py.AsList(f.Content.Dict()["args"])) != len(args) {
		return refused(c, http.StatusBadRequest, "Wrong number of arguments", "faas_wrong_args_number")
	}
	return nil
}

func wrongArgs(c *web.Ctx, f *models.FunctionEntity, args []any) *web.Response {
	if r := wrongNumber(c, f, args); r != nil {
		return r
	}
	names := py.AsList(f.Content.Dict()["args"])
	for _, a := range args {
		if !slices.Contains(names, py.AsDict(a)["key"]) {
			return refused(c, http.StatusBadRequest, "Not the same arguments", "faas_not_same_args")
		}
	}
	return nil
}

func notGranted(c *web.Ctx, f *models.FunctionEntity) *web.Response {
	return refused(c, http.StatusForbidden, fmt.Sprintf("This function '%s' is not granted for you", f.ID), "faas_not_exec_right")
}

// invoke stores the invocation then sends it to the consumers.
func invoke(c *web.Ctx, p py.Dict) (*models.InvocationEntity, *web.Response) {
	ctx, content := c.Context(), py.AsDict(p["content"])
	args := py.AsList(content["args"])
	if py.IsEmpty(content["state"]) {
		content["state"] = shared.InProgress
	}
	if r := unknownState(c, content["state"]); r != nil {
		return nil, r
	}
	f, r := invokedFunction(c, content["function_id"], builtinID)
	if r != nil {
		return nil, r
	}
	if !f.IsPublic && !isOwner(c.User, f.OwnerID) {
		return nil, notGranted(c, f)
	}
	if r := wrongArgs(c, f, args); r != nil {
		return nil, r
	}
	invoker := f.OwnerID
	if c.User != nil {
		invoker = c.User.ID
		if id, ok := p["invoker_id"].(int64); ok && py.IsTrue(c.User.IsAdmin) && py.IsNotEmpty(id) {
			invoker = id
		}
	}
	failed := func(err error) (*models.InvocationEntity, *web.Response) {
		r := web.Fail(err)
		return nil, &r
	}
	inv := &models.InvocationEntity{Content: models.JSON{V: content}, InvokerID: &invoker, CreatedAt: models.Now(), UpdatedAt: models.Now()}
	if err := db.Insert(ctx, inv); err != nil {
		return failed(err)
	}
	trace := &models.InvocationExecutionTraceEntity{InvocationID: inv.ID, Content: models.JSON{V: content}, InvokerID: &invoker, CreatedAt: models.Now(), UpdatedAt: models.Now()}
	if err := db.Insert(ctx, trace); err != nil {
		return failed(err)
	}
	// the credential of the caller goes to the function, it isn't stored
	sent := maps.Clone(content)
	sent["user_auth"] = c.Auth()
	err := pubsub.Default().Publish(ctx, shared.ConsumerGroup, shared.ConsumerChannel, py.Dict{"id": inv.ID, "invoker_id": p["invoker_id"], "content": sent})
	if err != nil {
		return failed(err)
	}
	if c.User == nil {
		logger.Infof(ctx, "[invoke] Invocation id = %s without invoker, set the invoker as the owner of the function (user_id = %d)", inv.ID, f.OwnerID)
	}
	return inv, nil
}

func invokeAsync(c *web.Ctx, p py.Dict) web.Response {
	inv, r := invoke(c, p)
	if r != nil {
		return *r
	}
	return done(http.StatusAccepted, py.KV{K: "id", V: inv.ID}, py.KV{K: "created_at", V: inv.CreatedAt}, py.KV{K: "updated_at", V: inv.UpdatedAt})
}

// invokeSync waits for the end of the invocation: it's returned as it is when it's
// still in progress after all the tries.
func invokeSync(c *web.Ctx, p py.Dict) (*models.InvocationEntity, *web.Response) {
	inv, r := invoke(c, p)
	if r != nil {
		return nil, r
	}
	id := inv.ID.String()
	for retry := range maxRetrySync {
		if inv, r = invocation(c, id); r != nil {
			return nil, r
		}
		state := py.Str(py.GetOrElse(inv.Content.Dict(), "state", "undefined"))
		logger.Debugf(c.Context(), "[invoke_sync] found invocation: id = %s, retry = %d, status = ok, state = %s", id, retry, state)
		if state != shared.InProgress {
			break
		}
		select {
		case <-c.Context().Done():
			// the caller is gone, the function goes on
			return inv, nil
		case <-time.After(waitSync):
		}
	}
	return inv, nil
}

func syncAnswer(c *web.Ctx, p py.Dict) web.Response {
	inv, r := invokeSync(c, p)
	if r != nil {
		return *r
	}
	return done(http.StatusOK, py.KV{K: "entity", V: models.Columns(inv)})
}

func createInvocation(c *web.Ctx) web.Response { return invokeAsync(c, c.Payload()) }

func createSyncInvocation(c *web.Ctx) web.Response { return syncAnswer(c, c.Payload()) }

// webhookPayload gives the raw body to the single argument of the function.
func webhookPayload(c *web.Ctx) (py.Dict, error) {
	key := "raw_data"
	if h := c.R.Header.Values("X-Arg-Key"); len(h) > 0 {
		key = h[len(h)-1]
	}
	body, err := io.ReadAll(c.R.Body)
	if err != nil {
		return nil, err
	}
	logger.Debugf(c.Context(), "[convert_to_invocation] creating invocation with body = %s with key = %s", body, key)
	return py.Dict{"invoker_id": nil, "content": py.Dict{
		"function_id": c.Str("function_id"), "args": []any{py.Dict{"key": key, "value": string(body)}},
		"state": nil, "result": nil, "user_id": nil, "user_auth": nil,
	}}, nil
}

func webhookInvocation(c *web.Ctx) web.Response {
	p, err := webhookPayload(c)
	if err != nil {
		return web.Detail(http.StatusBadRequest, "There was an error parsing the body")
	}
	return invokeAsync(c, p)
}

func webhookInvocationSync(c *web.Ctx) web.Response {
	p, err := webhookPayload(c)
	if err != nil {
		return web.Detail(http.StatusBadRequest, "There was an error parsing the body")
	}
	return syncAnswer(c, p)
}

func missingInvocation(c *web.Ctx, id string) *web.Response {
	return refused(c, http.StatusNotFound, fmt.Sprintf("Resource '%s' not found", id), "faas_not_found_invocation")
}

// invocation is one of the caller, any of them for an administrator and for the
// anonymous caller who has just created it.
func invocation(c *web.Ctx, id string) (*models.InvocationEntity, *web.Response) {
	inv, err := byID[models.InvocationEntity](c.Context(), id)
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if inv == nil || c.User != nil && !isOwner(c.User, py.Val(inv.InvokerID)) {
		return nil, missingInvocation(c, id)
	}
	return inv, nil
}

func findInvocationById(c *web.Ctx) web.Response {
	inv, r := invocation(c, c.Str("id"))
	if r != nil {
		return *r
	}
	return web.Entity(inv)
}

func findInvokerByInvocationId(c *web.Ctx) web.Response {
	inv, r := invocation(c, c.Str("id"))
	if r != nil {
		return *r
	}
	return ownerAnswer(c, inv.InvokerID)
}

// updateInvocation is called by the consumer once the function has run.
func updateInvocation(c *web.Ctx) web.Response {
	ctx, id, p := c.Context(), c.Str("id"), c.Payload()
	content := py.AsDict(p["content"])
	args := py.AsList(content["args"])
	if py.IsEmpty(content["state"]) {
		return *refused(c, http.StatusBadRequest, "State is mandatory", "faas_state_undefined")
	}
	if r := unknownState(c, content["state"]); r != nil {
		return *r
	}
	inv, err := byID[models.InvocationEntity](ctx, id)
	if err != nil {
		return c.Err(err)
	}
	if inv == nil {
		return *missingInvocation(c, id)
	}
	f, r := invokedFunction(c, content["function_id"], id)
	if r != nil {
		return *r
	}
	if r := wrongArgs(c, f, args); r != nil {
		return *r
	}
	if !isOwner(c.User, f.OwnerID) {
		return *notGranted(c, f)
	}
	invoker, r := ownerFrom(c, p, "invoker_username", "invoker_id", inv.InvokerID)
	if r != nil {
		return *r
	}
	inv.InvokerID, inv.Content, inv.UpdatedAt = invoker, models.JSON{V: content}, models.Now()
	set := py.Dict{"invoker_id": invoker, "content": inv.Content, "updated_at": inv.UpdatedAt}
	if _, err := db.Update[models.InvocationEntity](ctx, set, "WHERE id = $1", inv.ID); err != nil {
		return c.Err(err)
	}
	if _, err := db.Update[models.InvocationExecutionTraceEntity](ctx, set, "WHERE invocation_id = $1", inv.ID); err != nil {
		return c.Err(err)
	}
	if content["state"] != shared.InProgress {
		if err := shared.SendCallbacks(ctx, f.Content.Dict(), models.Alchemy(inv)); err != nil {
			return c.Err(err)
		}
	}
	return done(http.StatusOK, py.KV{K: "id", V: id}, py.KV{K: "updated_at", V: inv.UpdatedAt})
}

func findMyInvocations(c *web.Ctx) web.Response {
	l, err := db.List[models.InvocationEntity](c.Context(), "WHERE invoker_id = $3"+latestFirst, c.Int("start_index"), c.Int("max_results"), c.User.ID)
	if err != nil {
		return c.Err(err)
	}
	return page(c, columns(l))
}

func findAllInvocations(c *web.Ctx) web.Response {
	l, err := db.List[models.InvocationEntity](c.Context(), latestFirst, c.Int("start_index"), c.Int("max_results"))
	if err != nil {
		return c.Err(err)
	}
	ids := make([]int64, len(l))
	for i, v := range l {
		ids[i] = py.Val(v.InvokerID)
	}
	names, err := emails(c.Context(), ids)
	if err != nil {
		return c.Err(err)
	}
	out := make([]any, 0, len(l))
	for i, v := range l {
		out = append(out, py.Dict{
			"id": v.ID, "content": v.Content, "created_at": v.CreatedAt, "updated_at": v.UpdatedAt,
			"invoker": py.Dict{"id": v.InvokerID, "username": names[ids[i]]},
		})
	}
	return page(c, out)
}

func deleteInvocationById(c *web.Ctx) web.Response {
	inv, err := byID[models.InvocationEntity](c.Context(), c.Str("id"))
	if err != nil {
		return c.Err(err)
	}
	if inv != nil && isOwner(c.User, py.Val(inv.InvokerID)) {
		if _, err := db.Delete[models.InvocationEntity](c.Context(), "WHERE id = $1", inv.ID); err != nil {
			return c.Err(err)
		}
	}
	return done(http.StatusOK)
}

func deleteAllInvocations(c *web.Ctx) web.Response {
	if _, err := db.Delete[models.InvocationEntity](c.Context(), "WHERE invoker_id = $1", c.User.ID); err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK)
}
