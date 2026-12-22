// Package util holds small helpers shared by the domains.
package util

import (
	"context"
	"crypto/rand"
	"math/big"
	"os"
	"regexp"
	"strings"
	"time"

	"cwcloud-api/internal/jwt"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

const lowerDigits = "abcdefghijklmnopqrstuvwxyz0123456789"

func randInt(n int) int {
	i, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(i.Int64())
}

func pick(alphabet string, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[randInt(len(alphabet))]
	}
	return string(b)
}

// RandomBytes is a random string of lower case letters and digits.
func RandomBytes(n int) string { return pick(lowerDigits, n) }

// RandomPassword has lower and upper case letters, digits and a symbol.
func RandomPassword(length int) string {
	n := (length + 2) / 3
	b := []byte(pick(lowerDigits[:26], n) + pick("ABCDEFGHIJKLMNOPQRSTUVWXYZ", n) + pick("1234567890", n) + pick("$!%+-, ", 1))
	for i := len(b) - 1; i > 0; i-- {
		j := randInt(i + 1)
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

var passwordRules = []struct {
	re   *regexp.Regexp
	code string
}{
	{regexp.MustCompile(`\p{Nd}`), "password_no_number"},
	{regexp.MustCompile(`[A-Z]`), "password_no_upper"},
	{regexp.MustCompile(`[a-z]`), "password_no_lower"},
	{regexp.MustCompile("[ !#$%&'()*+, \\-./\\[\\\\\\]^_`{|}~\"]"), "password_no_symbol"},
}

// CheckPassword returns the i18n code of the broken rule, "" for a strong password.
func CheckPassword(p string) string {
	if len([]rune(p)) < 8 {
		return "password_too_short"
	}
	for _, r := range passwordRules {
		if !r.re.MatchString(p) {
			return r.code
		}
	}
	return ""
}

var (
	emailRe = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}\n?$`)
)

// IsEmail is the simple check of an address.
func IsEmail(v any) bool { return py.IsNotEmpty(v) && emailRe.MatchString(py.Str(v)) }

// IsForbidden tells whether the value has a character which is refused in a command.
func IsForbidden(v string) bool { return strings.ContainsAny(v, `'"&;|\$`) }

// UserToken is the short lived token (5 minutes) of the links sent by email.
func UserToken(u *models.User) (string, error) {
	now := time.Now()
	return jwt.Encode(py.Dict{
		"exp": float64(now.Add(5*time.Minute).UnixMicro()) / 1e6, "id": u.ID, "email": py.Deref(u.Email), "time": now.Format("01/02/2006, 15:04:05"),
	})
}

// DynamicNamesDisabled is DISABLE_DYNAMIC_NAMES.
func DynamicNamesDisabled() bool { return py.IsTrue(os.Getenv("DISABLE_DYNAMIC_NAMES")) }

// HashedName returns a random hash and the name suffixed by it.
func HashedName(name string) (hash, hashed string) {
	if DynamicNamesDisabled() {
		return "", name
	}
	hash = RandomBytes(6)
	return hash, name + "-" + hash
}

// Rehash is the name suffixed by its hash.
func Rehash(name string, hash any) string {
	if DynamicNamesDisabled() || py.IsEmpty(hash) {
		return name
	}
	return name + "-" + py.Str(hash)
}

// ParseDate reads the date formats accepted by the filters. With lastHour, a day
// alone is taken at its last second.
func ParseDate(_ context.Context, v any, lastHour bool) (time.Time, bool) {
	switch t := py.Deref(v).(type) {
	case time.Time:
		return t, true
	case string:
		s := strings.ReplaceAll(t, "/", "-")
		for _, l := range []string{"2006-1-2T15:4:5.999999Z", "2006-1-2T15:4:5", "2006-1-2 15:4:5"} {
			if d, err := time.ParseInLocation(l, s, time.Local); err == nil {
				return d, true
			}
		}
		if d, err := time.ParseInLocation("2006-1-2", s, time.Local); err == nil {
			if lastHour {
				d = d.Add(24*time.Hour - time.Second)
			}
			return d, true
		}
	}
	return time.Time{}, false
}

// JoinList is the "a;b;c" form of a list, any other value as it is.
func JoinList(v any) any {
	v = py.Deref(v)
	if py.IsEmpty(v) {
		return ""
	}
	l, ok := v.([]any)
	if !ok {
		return v
	}
	s := make([]string, len(l))
	for i, x := range l {
		s[i] = py.Str(x)
	}
	return strings.Join(s, ";")
}

var separators = regexp.MustCompile(`[,;]`)

// SplitList reads "a;b,c", or returns the list it's given.
func SplitList(v any) []any {
	v = py.Deref(v)
	out := []any{}
	if py.IsEmpty(v) {
		return out
	}
	if l, ok := v.([]any); ok {
		return l
	}
	for _, x := range separators.Split(py.Str(v), -1) {
		out = append(out, x)
	}
	return out
}

// RandomInt is a number of [0, n[, which can't be guessed.
func RandomInt(n int) int {
	i, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(i.Int64())
}
