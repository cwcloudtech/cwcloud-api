package faas

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/jwt"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// koMessage is the error of the IoT routes whose text is under "message".
func koMessage(c *web.Ctx, status int, message, i18n string) web.Response {
	return web.JSON(status, py.Obj{{K: "status", V: "ko"}, {K: "message", V: message}, {K: "i18n_code", V: i18n}, {K: "cid", V: c.CID()}})
}

func success(status int, message, i18n string, fields ...py.KV) web.Response {
	return web.JSON(status, append(py.Obj{{K: "status", V: "ok"}, {K: "message", V: message}, {K: "i18n_code", V: i18n}}, fields...))
}

func today() models.Date { return models.Date{Time: time.Now()} }

// ---- object types

func missingObjectType(c *web.Ctx) web.Response {
	return c.KO(http.StatusNotFound, "Object type not found", "object_type_not_found")
}

// objectType is the one of the path: of the caller, or any of them.
func objectType(c *web.Ctx, any bool) (*models.ObjectType, *web.Response) {
	t, err := byID[models.ObjectType](c.Context(), c.Str("object_type_id"))
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if t == nil || !any && t.UserID != c.User.ID {
		r := missingObjectType(c)
		return nil, &r
	}
	return t, nil
}

// checkObjectType validates the function and the triggers of the payload. With an
// owner, the function has to be one of his.
func checkObjectType(ctx context.Context, content py.Dict, owner *int64) (status int, detail string, err error) {
	id := py.AsStr(content["decoding_function"])
	if !py.IsUUID(id) {
		return http.StatusBadRequest, "Decoding function id is not valid", nil
	}
	f, err := byID[models.FunctionEntity](ctx, id)
	if err != nil {
		return 0, "", err
	}
	if f == nil || owner != nil && f.OwnerID != *owner {
		return http.StatusNotFound, "Decoding function id not found", nil
	}
	for _, v := range py.AsList(content["triggers"]) {
		id := py.AsStr(v)
		if !py.IsUUID(id) {
			return http.StatusBadRequest, "Trigger id is not valid", nil
		}
		t, err := byID[models.TriggerEntity](ctx, id)
		if err != nil {
			return 0, "", err
		}
		if t == nil {
			return http.StatusNotFound, fmt.Sprintf("Trigger with id %s not found", id), nil
		}
	}
	return 0, "", nil
}

func addObjectType(c *web.Ctx, owner int64, checked *int64) web.Response {
	content := py.AsDict(c.Payload()["content"])
	status, detail, err := checkObjectType(c.Context(), content, checked)
	if err != nil {
		return c.Err(err)
	}
	if status != 0 {
		return koMessage(c, status, detail, detail)
	}
	t := &models.ObjectType{UserID: owner, Content: models.JSON{V: content}, CreatedAt: today(), UpdatedAt: today()}
	if err := db.Insert(c.Context(), t); err != nil {
		return c.Err(err)
	}
	return success(http.StatusCreated, "Object type successfully created", "object_type_created", py.KV{K: "id", V: t.ID})
}

func objectTypeCreateObjectType(c *web.Ctx) web.Response {
	return addObjectType(c, c.User.ID, &c.User.ID)
}

func adminObjectTypeCreateObjectType(c *web.Ctx) web.Response {
	owner := c.User.ID
	if id, ok := c.Payload()["user_id"].(int64); ok && py.IsNotEmpty(id) {
		owner = id
	}
	return addObjectType(c, owner, nil)
}

// objectTypeChanges are the columns to update. The owner isn't changed when the
// administrator doesn't give one.
func objectTypeChanges(content py.Dict, owner any) py.Dict {
	set := py.Dict{"content": models.JSON{V: content}, "updated_at": today()}
	if owner != nil {
		set["user_id"] = owner
	}
	return set
}

func saveObjectType(c *web.Ctx, t *models.ObjectType, checked *int64, owner any) *web.Response {
	content := py.AsDict(c.Payload()["content"])
	status, detail, err := checkObjectType(c.Context(), content, checked)
	if err == nil && status != 0 {
		r := web.Detail(status, detail)
		return &r
	}
	if err == nil {
		_, err = db.Update[models.ObjectType](c.Context(), objectTypeChanges(content, owner), "WHERE id = $1", t.ID)
	}
	if err != nil {
		r := c.Err(err)
		return &r
	}
	return nil
}

func updateUserObjectType(c *web.Ctx) web.Response {
	t, r := objectType(c, false)
	if r != nil {
		return *r
	}
	if r := saveObjectType(c, t, &c.User.ID, nil); r != nil {
		return *r
	}
	return success(http.StatusOK, "Object type successfully updated", "object_type_updated")
}

func updateObjectTypeById(c *web.Ctx) web.Response {
	t, r := objectType(c, true)
	if r != nil {
		return *r
	}
	if r := saveObjectType(c, t, nil, c.Payload()["user_id"]); r != nil {
		return *r
	}
	return success(http.StatusOK, "Object type successfully updated", "object_type_updated", py.KV{K: "id", V: c.Str("object_type_id")})
}

func removeObjectType(c *web.Ctx, any bool) web.Response {
	t, r := objectType(c, any)
	if r != nil {
		return *r
	}
	if _, err := db.Delete[models.ObjectType](c.Context(), "WHERE id = $1", t.ID); err != nil {
		return c.Err(err)
	}
	return success(http.StatusOK, "Object type successfully deleted", "object_type_deleted")
}

func deleteUserObjectType(c *web.Ctx) web.Response { return removeObjectType(c, false) }

func deleteObjectTypeById(c *web.Ctx) web.Response { return removeObjectType(c, true) }

// list answers the rows as they are.
func list[T db.Entity](c *web.Ctx, suffix string, args ...any) web.Response {
	l, err := db.List[T](c.Context(), suffix, args...)
	if err != nil {
		return c.Err(err)
	}
	return web.OK(columns(l))
}

func getUserObjectTypes(c *web.Ctx) web.Response {
	return list[models.ObjectType](c, "WHERE user_id = $1", c.User.ID)
}

func getAllObjectTypes(c *web.Ctx) web.Response { return list[models.ObjectType](c, "") }

func oneObjectType(c *web.Ctx, any bool) web.Response {
	t, r := objectType(c, any)
	if r != nil {
		return *r
	}
	return web.Entity(t)
}

func getUserObjectType(c *web.Ctx) web.Response { return oneObjectType(c, false) }

func getObjectTypeById(c *web.Ctx) web.Response { return oneObjectType(c, true) }

func importObjectType(c *web.Ctx) web.Response {
	d, r := importedFile(c, "object_type_file")
	if r != nil {
		return *r
	}
	t := &models.ObjectType{UserID: c.User.ID, Content: models.JSON{V: d["content"]}, CreatedAt: today(), UpdatedAt: today()}
	if err := db.Insert(c.Context(), t); err != nil {
		return c.Err(err)
	}
	return success(http.StatusCreated, "Object type successfully imported", "object_type_imported", py.KV{K: "id", V: t.ID})
}

func exportObjectTypeById(c *web.Ctx) web.Response {
	t, r := objectType(c, py.IsTrue(c.User.IsAdmin))
	if r != nil {
		return *r
	}
	body, err := exported("object_type_"+c.Str("object_type_id")+".json", t)
	if err != nil {
		return c.Err(err)
	}
	return web.OK(body)
}

// ---- devices

// registerDeviceUser creates the account of the user of a device, with a generated
// password which is sent to him.
func registerDeviceUser(c *web.Ctx, email string, admin bool) error {
	ctx, password := c.Context(), util.RandomPassword(8)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	u := &models.User{
		Email: &email, Password: py.Ptr("$2b$" + string(hash[len("$2a$"):])),
		IsAdmin: py.Ptr(false), Confirmed: py.Ptr(admin), CreatedAt: py.Ptr(py.NowISO()),
	}
	if err := db.Insert(ctx, u); err != nil {
		return err
	}
	if err := gitlab.CreateUser(ctx, email); err != nil {
		return err
	}
	logger.Infof(ctx, "[add_device] user account created with %s", email)
	if admin {
		logger.Infof(ctx, "[add_device] user confirmation email without activation link sent to %s", email)
		mail.ConfirmationWithoutLink(ctx, email, password, "User confirmation")
		return nil
	}
	logger.Infof(ctx, "[add_device] user and device confirmation email sent to %s", email)
	token, err := util.UserToken(u)
	if err != nil {
		return err
	}
	mail.UserAndDeviceConfirmation(ctx, email, password, config.Domain+"/confirmation/"+token, "User and device confirmation")
	return nil
}

// createDevice is public: it registers the user of the device when he has no account.
func createDevice(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	email, typeID := py.AsStr(p["username"]), py.AsStr(p["typeobject_id"])
	admin := c.User != nil && py.IsTrue(c.User.IsAdmin)
	if !util.IsEmail(email) {
		return koMessage(c, http.StatusBadRequest, "Invalid email", "invalid_email")
	}
	// before anything else: accounts are created and emails are sent below
	var t *models.ObjectType
	if py.IsUUID(strings.ToLower(typeID)) {
		var err error
		if t, err = byID[models.ObjectType](ctx, typeID); err != nil {
			return c.Err(err)
		}
	}
	if t == nil {
		return koMessage(c, http.StatusNotFound, "TypeObject not found", "typeobject_not_found")
	}
	u, err := web.UserByEmail(ctx, email)
	switch {
	case err != nil:
		return c.Err(err)
	case u == nil:
		if err := registerDeviceUser(c, email, admin); err != nil {
			return c.Err(err)
		}
	case !admin:
		logger.Infof(ctx, "[add_device] device confirmation email sent to %s", *u.Email)
		token, err := util.UserToken(u)
		if err != nil {
			return c.Err(err)
		}
		mail.DeviceConfirmation(ctx, email, config.Domain+"/device-confirmation/"+token, "Device confirmation")
	}
	d := &models.Device{TypeobjectID: t.ID, Username: email, Active: admin}
	if err := db.Insert(ctx, d); err != nil {
		return c.Err(err)
	}
	return success(http.StatusCreated, "Device successfully created", "device_created", py.KV{K: "id", V: d.ID})
}

func confirmDevice(c *web.Ctx) web.Response {
	ctx := c.Context()
	invalid := koMessage(c, http.StatusBadRequest, "Invalid token", "invalid_token")
	claims, err := jwt.Decode(c.Str("token"))
	if err != nil || py.IsEmpty(claims["email"]) {
		return invalid
	}
	u, err := web.UserByEmail(ctx, claims["email"])
	if err != nil {
		return c.Err(err)
	}
	if u == nil {
		return c.KO(http.StatusNotFound, "user not found", "user_not_found")
	}
	d, err := db.First[models.Device](ctx, "WHERE username = $1 AND NOT active", u.Email)
	if err != nil {
		return c.Err(err)
	}
	if d != nil {
		if _, err := db.Update[models.Device](ctx, py.Dict{"active": true}, "WHERE id = $1", d.ID); err != nil {
			return c.Err(err)
		}
	}
	return success(http.StatusOK, "Device successfully confirmed", "device_confirmed")
}

func getDevices(c *web.Ctx) web.Response {
	return list[models.Device](c, "WHERE username = $1", c.User.Email)
}

func getAllDevices(c *web.Ctx) web.Response { return list[models.Device](c, "") }

func device(c *web.Ctx) (*models.Device, *web.Response) {
	d, err := byID[models.Device](c.Context(), c.Str("device_id"))
	var r web.Response
	switch {
	case err != nil:
		r = web.Fail(err)
	case d == nil:
		r = koMessage(c, http.StatusNotFound, "Device not found", "device_not_found")
	case py.Val(c.User.Email) != d.Username:
		r = koMessage(c, http.StatusUnauthorized, "Unauthorized", "unauthorized")
	default:
		return d, nil
	}
	return nil, &r
}

func getDevice(c *web.Ctx) web.Response {
	d, r := device(c)
	if r != nil {
		return *r
	}
	return web.Entity(d)
}

func dropDevice(c *web.Ctx, d *models.Device) web.Response {
	if _, err := db.Delete[models.Device](c.Context(), "WHERE id = $1", d.ID); err != nil {
		return c.Err(err)
	}
	return success(http.StatusOK, "Device successfully deleted", "device_deleted")
}

func deleteDevice(c *web.Ctx) web.Response {
	d, r := device(c)
	if r != nil {
		return *r
	}
	return dropDevice(c, d)
}

func removeDevice(c *web.Ctx) web.Response {
	d, err := byID[models.Device](c.Context(), c.Str("device_id"))
	if err != nil {
		return c.Err(err)
	}
	if d == nil {
		return c.KO(http.StatusNotFound, "Device not found", "device_not_found")
	}
	return dropDevice(c, d)
}

// ---- data

func getAllData(c *web.Ctx) web.Response { return list[models.Data](c, "") }

func getAllNumericData(c *web.Ctx) web.Response { return list[models.NumericData](c, "") }

func getAllStringData(c *web.Ctx) web.Response { return list[models.StringData](c, "") }

// decoder is the function of an object type which decodes the data of its devices: its
// single argument is named data.
func decoder(c *web.Ctx, id any) *web.Response {
	refuse := func(message, i18n string) *web.Response {
		r := koMessage(c, http.StatusNotFound, message, i18n)
		return &r
	}
	f, err := byID[models.FunctionEntity](c.Context(), id)
	if err != nil {
		r := web.Fail(err)
		return &r
	}
	if f == nil {
		return refuse("Decoding function not found", "decoding_function_not_found")
	}
	args := py.AsList(f.Content.Dict()["args"])
	switch {
	case len(args) == 0:
		return refuse("Decoding function 'data' argument not found", "decoding_function_data_argument_not_found")
	case len(args) > 1:
		return refuse("Decoding function has more than one argument", "decoding_function_has_more_than_one_argument")
	case args[0] != "data":
		return refuse("Decoding function key should be named 'data'", "decoding_function_key_should_be_named_data")
	}
	return nil
}

// createData decodes the content sent by a device then stores it, as a number when the
// result is one. The triggers of the object type have never been run from here (the
// call failed silently): the schedulers do it.
func createData(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	d, err := byID[models.Device](ctx, p["device_id"])
	if err != nil {
		return c.Err(err)
	}
	if d == nil || !py.IsTrue(c.User.IsAdmin) && d.Username != py.Val(c.User.Email) {
		return koMessage(c, http.StatusNotFound, "Device not found", "device_not_found")
	}
	if !d.Active {
		return koMessage(c, http.StatusForbidden, "Device not active", "device_not_active")
	}
	t, err := byID[models.ObjectType](ctx, d.TypeobjectID.String())
	if err != nil {
		return c.Err(err)
	}
	if t == nil {
		return koMessage(c, http.StatusNotFound, "TypeObject not found", "typeobject_not_found")
	}
	id := t.Content.Dict()["decoding_function"]
	if py.IsEmpty(id) {
		return web.OK(nil)
	}
	if r := decoder(c, id); r != nil {
		return *r
	}
	inv, r := invokeSync(c, py.Dict{"invoker_id": c.User.ID, "content": py.Dict{
		"function_id": id, "args": []any{py.Dict{"key": "data", "value": p["content"]}}, "state": nil, "result": nil, "user_id": nil, "user_auth": nil,
	}})
	if r != nil {
		o, ok := r.Body.(py.Obj)
		if !ok || o.Get("message") == nil {
			return *r
		}
		return koMessage(c, r.Status, py.Str(o.Get("message")), py.Str(o.Get("i18n_code")))
	}
	if err := storeData(ctx, d.ID, inv); err != nil {
		return c.Err(err)
	}
	return web.JSON(http.StatusCreated, py.Obj{{K: "status", V: "ok"}, {K: "message", V: "Data added successfully"}, {K: "cid", V: c.CID()}})
}

func storeData(ctx context.Context, device models.UUID, inv *models.InvocationEntity) error {
	result, ok := inv.Content.Dict()["result"].(string)
	if !ok {
		return errInvocation
	}
	now := models.Time{Time: time.Now().Truncate(time.Second)}
	return db.InTx(ctx, func(ctx context.Context) error {
		data := &models.Data{DeviceID: device, NormalizedContent: models.JSON{V: py.Dict{"status": "ok", "code": http.StatusOK, "entity": models.Alchemy(inv)}}, CreatedAt: now}
		if err := db.Insert(ctx, data); err != nil {
			return err
		}
		if s := strings.TrimSpace(result); py.IsNumeric(s) {
			if f, ok := py.ToFloat(s); ok {
				return db.Insert(ctx, &models.NumericData{DataID: data.ID, DeviceID: device, Key: "data", Value: f, CreatedAt: now})
			}
		}
		return db.Insert(ctx, &models.StringData{DataID: data.ID, DeviceID: device, Key: "data", Value: result, CreatedAt: now})
	})
}
