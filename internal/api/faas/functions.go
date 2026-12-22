package faas

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"

	"cwcloud-api/internal/db"
	shared "cwcloud-api/internal/faas"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
	"strings"
)

func findAllLanguages(*web.Ctx) web.Response {
	return done(http.StatusOK, py.KV{K: "languages", V: shared.Languages})
}

func unsupportedLanguage(c *web.Ctx, language any) *web.Response {
	if shared.IsLanguage(language) {
		return nil
	}
	return refused(c, http.StatusBadRequest, fmt.Sprintf("Programing language '%s' is not supported", py.Str(language)), "faas_language_not_supported")
}

func checkContent(c *web.Ctx, content py.Dict) *web.Response {
	if r := unsupportedLanguage(c, content["language"]); r != nil {
		return r
	}
	for _, cb := range py.AsList(content["callbacks"]) {
		if t := py.AsDict(cb)["type"]; !shared.IsCallbackType(t) {
			return refusedNoCID(http.StatusBadRequest, fmt.Sprintf("Callback type '%s' is not supported", py.Str(t)), "faas_callback_type_not_supported")
		}
	}
	return nil
}

func createFunction(c *web.Ctx) web.Response {
	p := c.Payload()
	content := py.AsDict(p["content"])
	if py.IsEmpty(content["name"]) {
		return *refused(c, http.StatusBadRequest, "Function name is missing", "faas_function_name_missing")
	}
	if r := checkContent(c, content); r != nil {
		return *r
	}
	f := &models.FunctionEntity{OwnerID: ownerOf(c, p), IsPublic: py.IsTrue(p["is_public"]), IsProtected: py.IsTrue(p["is_protected"]), Content: models.JSON{V: content}}
	f.CreatedAt, f.UpdatedAt = models.Now(), models.Now()
	if err := db.Insert(c.Context(), f); err != nil {
		return c.Err(err)
	}
	return done(http.StatusCreated, py.KV{K: "id", V: f.ID}, py.KV{K: "created_at", V: f.CreatedAt}, py.KV{K: "updated_at", V: f.UpdatedAt})
}

func updateFunction(c *web.Ctx) web.Response {
	id, p := c.Str("id"), c.Payload()
	content := py.AsDict(p["content"])
	f, err := byID[models.FunctionEntity](c.Context(), id)
	if err != nil {
		return c.Err(err)
	}
	if f == nil {
		return *refused(c, http.StatusNotFound, fmt.Sprintf("Resource '%s' not found", id), "not_found")
	}
	if !isOwner(c.User, f.OwnerID) {
		return *refused(c, http.StatusForbidden, fmt.Sprintf("You have no write right on '%s' function", id), "faas_not_write_right")
	}
	if r := checkContent(c, content); r != nil {
		return *r
	}
	owner, r := ownerFrom(c, p, "owner_username", "owner_id", &f.OwnerID)
	if r != nil {
		return *r
	}
	now := models.Now()
	_, err = db.Update[models.FunctionEntity](c.Context(), py.Dict{
		"owner_id": *owner, "is_public": py.IsTrue(p["is_public"]), "is_protected": py.IsTrue(p["is_protected"]),
		"content": models.JSON{V: content}, "updated_at": now,
	}, "WHERE id = $1", f.ID)
	if err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK, py.KV{K: "id", V: id}, py.KV{K: "updated_at", V: now})
}

// function is the one of the path, when the caller can run it.
func function(c *web.Ctx) (*models.FunctionEntity, *web.Response) {
	id := c.Str("id")
	f, err := byID[models.FunctionEntity](c.Context(), id)
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if f == nil {
		return nil, refusedNoCID(http.StatusNotFound, fmt.Sprintf("Resource '%s' not found", id), "not_found")
	}
	if !f.IsPublic && !isOwner(c.User, f.OwnerID) {
		return nil, refusedNoCID(http.StatusForbidden, fmt.Sprintf("You have no exec right on '%s' function", id), "faas_not_exec_right")
	}
	shared.RestructureCallbacks(f.Content.Dict())
	return f, nil
}

func findFunctionById(c *web.Ctx) web.Response {
	f, r := function(c)
	if r != nil {
		return *r
	}
	return web.Entity(f)
}

func findOwnerByFunctionId(c *web.Ctx) web.Response {
	f, r := function(c)
	if r != nil {
		return *r
	}
	return ownerAnswer(c, &f.OwnerID)
}

func ownerAnswer(c *web.Ctx, id *int64) web.Response {
	var email any
	if id != nil {
		m, err := emails(c.Context(), []int64{*id})
		if err != nil {
			return c.Err(err)
		}
		email = m[*id]
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "username", V: email}, {K: "id", V: id}})
}

func deleteFunctionById(c *web.Ctx) web.Response {
	id := c.Str("id")
	f, err := byID[models.FunctionEntity](c.Context(), id)
	if err != nil {
		return c.Err(err)
	}
	if f == nil {
		return done(http.StatusOK)
	}
	if !isOwner(c.User, f.OwnerID) {
		return *refusedNoCID(http.StatusForbidden, fmt.Sprintf("You have no write right on '%s' function", id), "faas_not_write_right")
	}
	if f.IsProtected {
		return *refusedNoCID(http.StatusForbidden, "You cannot delete a protected function", "faas_function_protected")
	}
	if _, err := db.Delete[models.FunctionEntity](c.Context(), "WHERE id = $1", f.ID); err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK)
}

func findMyFunctions(c *web.Ctx) web.Response {
	l, err := db.List[models.FunctionEntity](c.Context(), "WHERE owner_id = $3"+latestFirst, c.Int("start_index"), c.Int("max_results"), c.User.ID)
	if err != nil {
		return c.Err(err)
	}
	for _, f := range l {
		shared.RestructureCallbacks(f.Content.Dict())
	}
	return page(c, columns(l))
}

func findAllFunctions(c *web.Ctx) web.Response {
	l, err := db.List[models.FunctionEntity](c.Context(), latestFirst, c.Int("start_index"), c.Int("max_results"))
	if err != nil {
		return c.Err(err)
	}
	ids := make([]int64, len(l))
	for i, f := range l {
		ids[i] = f.OwnerID
	}
	names, err := emails(c.Context(), ids)
	if err != nil {
		return c.Err(err)
	}
	out := make([]any, 0, len(l))
	for _, f := range l {
		out = append(out, py.Dict{
			"id": f.ID, "is_public": f.IsPublic, "content": shared.RestructureCallbacks(f.Content.Dict()), "created_at": f.CreatedAt, "updated_at": f.UpdatedAt,
			"owner": py.Dict{"id": f.OwnerID, "username": names[f.OwnerID]},
		})
	}
	return page(c, out)
}

// exported is the file of an entity, in base64.
func exported(name string, entity any) (py.Obj, error) {
	b, err := py.Dumps(models.Alchemy(entity))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(b), "", "    "); err != nil {
		return nil, err
	}
	return py.Obj{{K: "file_name", V: name}, {K: "blob", V: base64.StdEncoding.EncodeToString(out.Bytes())}}, nil
}

// exportFunctionById gives the code and the environment variables of the function:
// the caller needs the same right as for reading it.
func exportFunctionById(c *web.Ctx) web.Response {
	f, r := function(c)
	if r != nil {
		if o, ok := r.Body.(py.Obj); ok && r.Status == http.StatusNotFound {
			r.Body = append(o, py.KV{K: "cid", V: c.CID()})
		}
		return *r
	}
	body, err := exported("function-"+py.Str(f.Content.Dict()["name"])+".json", f)
	if err != nil {
		return c.Err(err)
	}
	return web.OK(body)
}

// importedFile is the JSON object of the uploaded file, whose content is an object.
func importedFile(c *web.Ctx, field string) (py.Dict, *web.Response) {
	f, err := c.File(field)
	if err != nil || f == nil {
		return nil, refused(c, http.StatusBadRequest, "The file can't be read", "invalid_file")
	}
	v, err := py.Decode(f.Content)
	d := py.AsDict(v)
	if _, ok := d["content"].(py.Dict); err != nil || !ok {
		return nil, refused(c, http.StatusBadRequest, "The file isn't a valid export", "invalid_file")
	}
	return d, nil
}

func importFunction(c *web.Ctx) web.Response {
	d, r := importedFile(c, "function_file")
	if r != nil {
		return *r
	}
	public, ok := d["is_public"].(bool)
	if !ok {
		return *refused(c, http.StatusBadRequest, "The file isn't a valid export", "invalid_file")
	}
	f := &models.FunctionEntity{OwnerID: c.User.ID, IsPublic: public, Content: models.JSON{V: d["content"]}, CreatedAt: models.Now(), UpdatedAt: models.Now()}
	if err := db.Insert(c.Context(), f); err != nil {
		return c.Err(err)
	}
	body := models.Alchemy(f)
	body["id"] = f.ID
	return web.OK(body)
}

func generateTpl(c *web.Ctx) web.Response {
	p := c.Payload()
	if r := unsupportedLanguage(c, p["language"]); r != nil {
		return *r
	}
	language := py.AsStr(p["language"])
	args := []string{}
	for _, a := range py.AsList(p["args"]) {
		s := py.AsStr(a)
		if language == "go" {
			s += " string"
		}
		args = append(args, s)
	}
	// the names of these templates end with .j2: nothing is escaped
	text, err := jinja.RenderFile("faas/handle/handle."+shared.Ext(language)+".j2", py.Dict{"args": strings.Join(args, ", ")})
	if err != nil {
		return c.Err(err)
	}
	return done(http.StatusOK, py.KV{K: "template", V: text})
}
