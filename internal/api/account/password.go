package account

import (
	"errors"
	"net/http"

	"golang.org/x/crypto/bcrypt"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

const (
	bcryptCost = 12
	// bcrypt ignores what comes next
	bcryptMax = 72
)

func bcryptInput(password string) []byte {
	b := []byte(password)
	return b[:min(len(b), bcryptMax)]
}

// hashPassword is a bcrypt hash, in the $2b$ form of the existing ones.
func hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword(bcryptInput(password), bcryptCost)
	if err != nil {
		return "", err
	}
	return "$2b$" + string(h[len("$2a$"):]), nil
}

// verifyPassword is false for an account without password. An unreadable hash
// is an error.
func verifyPassword(password string, hash *string) (bool, error) {
	if hash == nil {
		return false, nil
	}
	err := bcrypt.CompareHashAndPassword([]byte(*hash), bcryptInput(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return false, nil
	}
	return err == nil, err
}

// resetPasswordResetPassword sets the password of an user, a generated one when the
// administrator doesn't choose it.
func resetPasswordResetPassword(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	email, password := py.AsStr(p["email"]), py.AsStr(p["password"])
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return c.KO(http.StatusNotFound, "User not found", "user_not_found")
	}
	generated := py.IsEmpty(password)
	if generated {
		password = util.RandomBytes(24)
	} else if code := util.CheckPassword(password); code != "" {
		return c.KO(http.StatusBadRequest, "password not valid", code)
	}
	hash, err := hashPassword(password)
	if err != nil {
		return web.Fail(err)
	}
	if _, err := db.Update[models.User](ctx, py.Dict{"password": hash}, "WHERE id = $1", user.ID); err != nil {
		return web.Fail(err)
	}
	mail.Send(ctx, email, "Your password changed:<ul><li> your new password is: "+password+"</ul>", "Reset Password")
	if generated {
		return done(http.StatusOK, "User successfully updated", "user_updated", py.KV{K: "new_password", V: password})
	}
	return done(http.StatusOK, "User successfully updated", "user_updated")
}
