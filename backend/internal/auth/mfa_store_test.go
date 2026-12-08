package auth

import (
	"testing"
	"time"
)

func TestMFARequiresCode(t *testing.T) {
	s, err := OpenMFA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.HasTOTP("ana@org.dev") || !s.CheckTOTP("ana@org.dev", "", time.Now()) {
		t.Fatal("empty store should not demand a code")
	}
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0).UTC()
	code, err := TOTPCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmTOTP("ana@org.dev", secret, "000000", now); err == nil && code != "000000" {
		t.Fatal("bad confirm accepted")
	}
	if err := s.ConfirmTOTP("ana@org.dev", secret, code, now); err != nil {
		t.Fatal(err)
	}
	if !s.HasTOTP("ana@org.dev") {
		t.Fatal("TOTP não registrado")
	}
	// The code used to confirm cannot log in again: TOTP codes are single use.
	if s.CheckTOTP("ana@org.dev", code, now) {
		t.Fatal("replay do código de confirmação aceito")
	}
	later := now.Add(30 * time.Second)
	next, err := TOTPCode(secret, later)
	if err != nil {
		t.Fatal(err)
	}
	if next != "000000" && s.CheckTOTP("ana@org.dev", "000000", later) {
		t.Fatal("código errado aceito")
	}
	if !s.CheckTOTP("ana@org.dev", next, later) {
		t.Fatal("código novo recusado")
	}
	if s.CheckTOTP("ana@org.dev", next, later) {
		t.Fatal("replay aceito")
	}
}
