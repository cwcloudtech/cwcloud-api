package account

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- the algorithm of the Yubico protocol and of the TOTP
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

const (
	typeKey = "security_key"
	typeApp = "auth_app"
)

var (
	yubicoID     = os.Getenv("YUBICO_CLIENT_ID")
	yubicoSecret = os.Getenv("YUBICO_SECRET_KEY")
	yubicoURL    = "https://api.yubico.com/wsapi/2.0/verify"
	yubicoClient = &http.Client{Timeout: 10 * time.Second}
)

func getMFAMethods(c *web.Ctx) web.Response {
	methods, err := mfaMethods(c.Context(), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "methods", V: methods}})
}

func deleteUserMethods(c *web.Ctx) web.Response { return deleteMethodsOf(c, c.User.ID) }

func deleteMethodsOf(c *web.Ctx, userID any) web.Response {
	if _, err := db.Delete[models.Mfa](c.Context(), "WHERE user_id = $1", userID); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "2fa successfully deleted", "")
}

// deleteMFA removes one of the methods of the caller.
func deleteMFA(c *web.Ctx) web.Response {
	n, err := db.Delete[models.Mfa](c.Context(), "WHERE id = $1 AND user_id = $2", c.Str("method_id"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	if n == 0 {
		return c.KO(http.StatusNotFound, "2fa method not found", "2fa_method_not_found")
	}
	return done(http.StatusOK, "successfully deleted mfa method", "")
}

func getUserMfaMethods(c *web.Ctx) web.Response {
	methods, err := mfaMethods(c.Context(), c.Str("user_id"))
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "methods", V: methods}})
}

func deleteUserMethod(c *web.Ctx) web.Response { return deleteMethodsOf(c, c.Str("user_id")) }

func deleteMethod(c *web.Ctx) web.Response {
	n, err := db.Delete[models.Mfa](c.Context(), "WHERE id = $1", c.Str("method_id"))
	if err != nil {
		return web.Fail(err)
	}
	if n == 0 {
		return c.KO(http.StatusNotFound, "2fa method not found", "")
	}
	return done(http.StatusOK, "successfully deleted mfa method", "")
}

func methodOf(ctx context.Context, userID int64, kind string) (*models.Mfa, error) {
	return db.First[models.Mfa](ctx, "WHERE user_id = $1 AND type = $2", userID, kind)
}

func addMethod(c *web.Ctx, kind, code string) (py.Dict, error) {
	m := &models.Mfa{UserID: &c.User.ID, Type: &kind, OTPCode: &code}
	if err := db.Insert(c.Context(), m); err != nil {
		return nil, err
	}
	return db.Alchemy(c.Context(), m)
}

func invalidCode(c *web.Ctx) web.Response {
	return c.KO(http.StatusBadRequest, "Invalid code", "invalid_code")
}

// keyID is the public identity of a Yubikey, the beginning of its codes.
func keyID(code string) string { return code[:min(len(code), 12)] }

func registerU2f(c *web.Ctx) web.Response {
	code := py.AsStr(c.Payload()["code"])
	if err := verifyYubikey(c.Context(), code); err != nil {
		return invalidCode(c)
	}
	existing, err := methodOf(c.Context(), c.User.ID, typeKey)
	if err != nil {
		return web.Fail(err)
	}
	if existing != nil {
		return done(http.StatusBadRequest, "u2f already added", "")
	}
	method, err := addMethod(c, typeKey, keyID(code))
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "method", V: method}})
}

// verified opens the session of an user whose second factor is checked.
func verified(c *web.Ctx) web.Response {
	token, err := openSession(c.Context(), c.User, true)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "token", V: token}})
}

func verifyU2f(c *web.Ctx) web.Response {
	code := py.AsStr(c.Payload()["code"])
	method, err := methodOf(c.Context(), c.User.ID, typeKey)
	if err != nil {
		return web.Fail(err)
	}
	if method == nil || keyID(code) != py.Val(method.OTPCode) || verifyYubikey(c.Context(), code) != nil {
		return invalidCode(c)
	}
	return verified(c)
}

// signYubico is the HMAC of the sorted parameters.
func signYubico(key []byte, params []string) string {
	sort.Strings(params)
	h := hmac.New(sha1.New, key)
	h.Write([]byte(strings.Join(params, "&")))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// verifyYubikey asks Yubico whether the code is a new one (validation protocol 2.0).
func verifyYubikey(ctx context.Context, otp string) error {
	key, err := base64.StdEncoding.DecodeString(yubicoSecret)
	if err != nil {
		return err
	}
	nonce := util.RandomBytes(25)
	query := url.Values{"id": {yubicoID}, "otp": {otp}, "nonce": {nonce}}.Encode()
	if len(key) > 0 {
		query += "&h=" + url.QueryEscape(signYubico(key, strings.Split(query, "&")))
	}
	var body []byte
	for try := range 3 {
		if try > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, yubicoURL+"?"+query, nil)
		if err != nil {
			return err
		}
		resp, err := yubicoClient.Do(req)
		if err != nil {
			return err
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode < 500 {
			break
		}
	}
	return checkYubico(string(body), otp, nonce, key)
}

// checkYubico accepts an OK for this very code and nonce, signed when there's a key.
func checkYubico(body, otp, nonce string, key []byte) error {
	values, params := map[string]string{}, []string{}
	for _, line := range strings.Split(body, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		values[k] = v
		if k != "h" {
			params = append(params, k+"="+v)
		}
	}
	if len(key) > 0 && !hmac.Equal([]byte(values["h"]), []byte(signYubico(key, params))) {
		return errors.New("yubico: invalid signature")
	}
	if values["status"] != "OK" || values["otp"] != otp || values["nonce"] != nonce {
		return fmt.Errorf("yubico: %s", values["status"])
	}
	return nil
}

// totp is the current code of an authenticator application (RFC 6238: SHA1, 6 digits,
// 30 seconds).
func totp(secret string, at time.Time) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(strings.ToUpper(secret), "="))
	if err != nil {
		return "", err
	}
	if len(key) < 10 {
		return "", errors.New("the secret is too short")
	}
	h := hmac.New(sha1.New, key)
	_ = binary.Write(h, binary.BigEndian, at.Unix()/30)
	sum := h.Sum(nil)
	offset := sum[len(sum)-1] & 0xf
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:])&0x7fffffff)%1000000), nil
}

func isCurrentCode(secret, code string) bool {
	expected, err := totp(secret, time.Now())
	return err == nil && subtle.ConstantTimeCompare([]byte(expected), []byte(code)) == 1
}

// get2fa proposes a new secret: it's only saved by register2fa.
func get2fa(c *web.Ctx) web.Response {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return web.Fail(err)
	}
	secret := base32.StdEncoding.EncodeToString(b)
	company := "None"
	if v, ok := os.LookupEnv("COMPANY_NAME"); ok {
		company = v
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "auth_uri", V: provisioningURI(secret, py.Str(c.User.Email), company+" cloud")}, {K: "otp_code", V: secret}})
}

// provisioningURI is the content of the QR code of the application.
func provisioningURI(secret, name, issuer string) string {
	quote := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return "otpauth://totp/" + quote(issuer) + ":" + quote(name) + "?secret=" + secret + "&issuer=" + quote(issuer)
}

func register2fa(c *web.Ctx) web.Response {
	p := c.Payload()
	code, secret := py.AsStr(p["code"]), py.AsStr(p["otp_code"])
	existing, err := methodOf(c.Context(), c.User.ID, typeApp)
	if err != nil {
		return web.Fail(err)
	}
	if existing != nil {
		return done(http.StatusBadRequest, "2fa already added", "")
	}
	if !isCurrentCode(secret, code) {
		return c.KO(http.StatusBadRequest, "failed", "")
	}
	method, err := addMethod(c, typeApp, secret)
	if err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "2fa activated", "", py.KV{K: "method", V: method})
}

func post(c *web.Ctx) web.Response {
	method, err := methodOf(c.Context(), c.User.ID, typeApp)
	if err != nil {
		return web.Fail(err)
	}
	if method == nil {
		return c.KO(http.StatusNotFound, "2fa method not found", "2fa_method_not_found")
	}
	if !isCurrentCode(py.Val(method.OTPCode), py.AsStr(c.Payload()["code"])) {
		return c.KO(http.StatusBadRequest, "2fa authentification failed", "invalid_code")
	}
	return verified(c)
}
