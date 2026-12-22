package account

import (
	"strings"
	"testing"
	"time"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// The hashes of the existing accounts were written by passlib.
func TestPasslibHash(t *testing.T) {
	hash := "$2b$12$CmTm8xCrg08QdqjpcSQI7OOoRG6d.y3NjKmK.lOhvoohmfYKPlBje"
	// 80 bytes: what's after the 72nd is ignored
	password := strings.Repeat("é", 40)
	if ok, err := verifyPassword(password, &hash); !ok || err != nil {
		t.Fatalf("refused: %v %v", ok, err)
	}
	if ok, err := verifyPassword("other", &hash); ok || err != nil {
		t.Fatalf("a wrong password: %v %v", ok, err)
	}
	mine, err := hashPassword(password)
	if err != nil || !strings.HasPrefix(mine, "$2b$12$") || len(mine) != 60 {
		t.Fatalf("hash %q %v", mine, err)
	}
	if ok, _ := verifyPassword(password, &mine); !ok {
		t.Fatal("its own hash is refused")
	}
}

func TestTOTP(t *testing.T) {
	// computed by pyotp
	for _, secret := range []string{"JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", "jbswy3dpehpk3pxpjbswy3dpehpk3pxp"} {
		if code, err := totp(secret, time.Unix(1111111109, 0)); code != "088309" || err != nil {
			t.Errorf("%s: %q %v", secret, code, err)
		}
	}
	for _, secret := range []string{"", "JBSWY3DP", "not base 32!"} {
		if isCurrentCode(secret, "") {
			t.Errorf("%q is accepted", secret)
		}
	}
}

func TestCheckYubico(t *testing.T) {
	key := []byte("secret")
	body := func(status, otp, nonce string, key []byte) string {
		h := signYubico(key, []string{"status=" + status, "otp=" + otp, "nonce=" + nonce, "sl=100"})
		return "h=" + h + "\r\nsl=100\r\nstatus=" + status + "\r\notp=" + otp + "\r\nnonce=" + nonce + "\r\n"
	}
	if err := checkYubico(body("OK", "o", "n", key), "o", "n", key); err != nil {
		t.Error(err)
	}
	for name, b := range map[string]string{
		"replayed":    body("REPLAYED_OTP", "o", "n", key),
		"other code":  body("OK", "x", "n", key),
		"other nonce": body("OK", "o", "x", key),
		"forged":      body("OK", "o", "n", []byte("wrong")),
		"empty":       "",
	} {
		if checkYubico(b, "o", "n", key) == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

func TestResetToken(t *testing.T) {
	u := &models.User{ID: 1, Email: py.Ptr("a@b.c"), Password: py.Ptr("hash")}
	token := func(purpose string, ttl time.Duration) string {
		s, err := linkToken(u, purpose, ttl, py.Dict{"version": passwordVersion(u)})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	valid := token(purposeReset, time.Minute)
	if !isResetToken(valid, u) {
		t.Fatal("the token is refused")
	}
	if isResetToken(token(purposeConfirmation, time.Minute), u) || isResetToken(token(purposeReset, -time.Minute), u) {
		t.Error("another or an expired token is accepted")
	}
	u.Password = py.Ptr("new hash")
	if isResetToken(valid, u) {
		t.Error("the link works twice")
	}
}

func TestPaginate(t *testing.T) {
	data := []any{1, 2, 3, 4, 5}
	for _, c := range []struct {
		page, size, count int64
		next              bool
	}{{1, 2, 2, true}, {2, 2, 2, false}, {3, 2, 1, false}, {9, 2, 0, false}, {0, 2, 0, true}, {-1, 2, 2, true}, {1, 0, 0, true}} {
		p := paginate(data, "/user", c.page, c.size)
		got, _ := p.Get("data").([]any)
		if int64(len(got)) != c.count || (p.Get("next") != "") != c.next {
			t.Errorf("page %d of %d: %v next=%v", c.page, c.size, got, p.Get("next"))
		}
	}
}

func TestAuditDate(t *testing.T) {
	for value, want := range map[string]string{
		"2020-01-01": "2020-01-02T00:00:00", "20200101": "2020-01-02T00:00:00", "2020-01-01 10": "2020-01-01T10:00:00",
		"2020-01-01T10:00:00": "2020-01-01T10:00:00", "1700000000": "", "nope": "", "2020-1-1": "", "2020-02-31": "",
	} {
		d, ok := auditDate(value, true)
		got := ""
		if ok {
			got = d.(models.Time).Format("2006-01-02T15:04:05")
		}
		if got != want {
			t.Errorf("%s: %q, want %q", value, got, want)
		}
	}
}
