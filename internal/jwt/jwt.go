// Package jwt signs and reads the tokens of the API (HS256, JWT_SECRET_KEY).
package jwt

import (
	"errors"
	"regexp"

	"github.com/golang-jwt/jwt/v5"

	"cwcloud-api/internal/py"
)

var (
	secret = []byte(py.Env("JWT_SECRET_KEY", "changeit"))
	scheme = regexp.MustCompile(`^[A-Za-z]+\s+`)
	parser = jwt.NewParser(jwt.WithValidMethods([]string{"HS256", "HS384", "HS512"}), jwt.WithJSONNumber())

	// ErrExpired is returned by Decode for a valid token whose date is over.
	ErrExpired = errors.New("Signature has expired.")
)

// Decode checks the token (with or without its "Bearer ") and returns its claims.
func Decode(token string) (py.Dict, error) {
	claims := jwt.MapClaims{}
	_, err := parser.ParseWithClaims(scheme.ReplaceAllString(token, ""), claims, func(*jwt.Token) (any, error) { return secret, nil })
	if errors.Is(err, jwt.ErrTokenExpired) && !errors.Is(err, jwt.ErrTokenSignatureInvalid) {
		return nil, ErrExpired
	}
	if err != nil {
		return nil, err
	}
	d, _ := py.Numbers(py.Dict(claims)).(py.Dict)
	return d, nil
}

// Encode signs the claims.
func Encode(claims py.Dict) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims(claims)).SignedString(secret)
}
