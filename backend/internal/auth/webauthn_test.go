package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"testing"
)

func TestPasskeyVerify(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cred := PasskeyFromPrivate(priv, "cred-1")
	authData := []byte("auth-data-demo")
	clientData := []byte(`{"type":"webauthn.get","challenge":"abc","origin":"http://localhost"}`)
	sig := SignAssertion(priv, authData, clientData)
	if err := cred.VerifyAssertion(authData, clientData, sig); err != nil {
		t.Fatal(err)
	}
	if err := cred.VerifyAssertion(authData, []byte("other"), sig); err == nil {
		t.Fatal("accepted bad client data")
	}
}

func TestPasskeyCheckAssertion(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cred := PasskeyFromPrivate(priv, "cred-1")
	rp := sha256.Sum256([]byte("painel.example"))
	authData := append(append([]byte{}, rp[:]...), 0x01, 0, 0, 0, 5)
	clientData := []byte(`{"type":"webauthn.get","challenge":"abc","origin":"https://painel.example"}`)
	sig := SignAssertion(priv, authData, clientData)
	n, err := cred.CheckAssertion(authData, clientData, sig, "abc", "https://painel.example", "painel.example", 4)
	if err != nil || n != 5 {
		t.Fatalf("%d %v", n, err)
	}
	cases := map[string]func() error{
		"desafio": func() error {
			_, err := cred.CheckAssertion(authData, clientData, sig, "xyz", "https://painel.example", "painel.example", 4)
			return err
		},
		"origem": func() error {
			_, err := cred.CheckAssertion(authData, clientData, sig, "abc", "https://evil.example", "painel.example", 4)
			return err
		},
		"rp": func() error {
			_, err := cred.CheckAssertion(authData, clientData, sig, "abc", "https://painel.example", "evil.example", 4)
			return err
		},
		"contador": func() error {
			_, err := cred.CheckAssertion(authData, clientData, sig, "abc", "https://painel.example", "painel.example", 5)
			return err
		},
	}
	for name, run := range cases {
		if run() == nil {
			t.Errorf("%s: aceitou", name)
		}
	}
}
