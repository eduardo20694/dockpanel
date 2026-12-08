package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
)

// Passkey is a stored P-256 credential. The private key never leaves the authenticator.
type Passkey struct {
	ID string `json:"id"`
	X  string `json:"x"`
	Y  string `json:"y"`
}

func NewChallenge() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (p Passkey) key() (*ecdsa.PublicKey, error) {
	xb, err := base64.RawURLEncoding.DecodeString(p.X)
	if err != nil {
		return nil, err
	}
	yb, err := base64.RawURLEncoding.DecodeString(p.Y)
	if err != nil {
		return nil, err
	}
	x, y := new(big.Int).SetBytes(xb), new(big.Int).SetBytes(yb)
	if !elliptic.P256().IsOnCurve(x, y) {
		return nil, errors.New("chave da passkey fora da curva P-256")
	}
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, nil
}

// CheckAssertion is the full WebAuthn login check: clientDataJSON must be a
// webauthn.get for this challenge and origin, authenticatorData must carry
// the RP id hash with the user-present flag, the signature counter must move
// forward (when the authenticator keeps one), and the signature must verify.
// It returns the new counter to store.
func (p Passkey) CheckAssertion(authData, clientData, sig []byte, challenge, origin, rpID string, lastCount uint32) (uint32, error) {
	var cd struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Origin    string `json:"origin"`
	}
	if err := json.Unmarshal(clientData, &cd); err != nil {
		return 0, errors.New("clientDataJSON inválido")
	}
	if cd.Type != "webauthn.get" {
		return 0, errors.New("tipo de asserção inesperado")
	}
	if challenge == "" || subtle.ConstantTimeCompare([]byte(cd.Challenge), []byte(challenge)) != 1 {
		return 0, errors.New("desafio não confere")
	}
	if origin == "" || cd.Origin != origin {
		return 0, errors.New("origem não confere")
	}
	if len(authData) < 37 {
		return 0, errors.New("authenticatorData curto")
	}
	rpHash := sha256.Sum256([]byte(rpID))
	if subtle.ConstantTimeCompare(authData[:32], rpHash[:]) != 1 {
		return 0, errors.New("RP id não confere")
	}
	if authData[32]&0x01 == 0 {
		return 0, errors.New("usuário não presente")
	}
	count := binary.BigEndian.Uint32(authData[33:37])
	if (count != 0 || lastCount != 0) && count <= lastCount {
		return 0, errors.New("contador da passkey não avançou (possível clone)")
	}
	if err := p.VerifyAssertion(authData, clientData, sig); err != nil {
		return 0, err
	}
	return count, nil
}

// VerifyAssertion checks only the signature over authenticatorData ||
// SHA-256(clientDataJSON). Logins must go through CheckAssertion.
func (p Passkey) VerifyAssertion(authData, clientData, sig []byte) error {
	pub, err := p.key()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(clientData)
	msg := append(append([]byte{}, authData...), sum[:]...)
	digest := sha256.Sum256(msg)
	if !ecdsa.VerifyASN1(pub, digest[:], sig) {
		return errors.New("assinatura da passkey inválida")
	}
	return nil
}

// SignAssertion is the test authenticator.
func SignAssertion(priv *ecdsa.PrivateKey, authData, clientData []byte) []byte {
	sum := sha256.Sum256(clientData)
	msg := append(append([]byte{}, authData...), sum[:]...)
	digest := sha256.Sum256(msg)
	sig, _ := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	return sig
}

func PasskeyFromPrivate(priv *ecdsa.PrivateKey, id string) Passkey {
	return Passkey{
		ID: id,
		X:  base64.RawURLEncoding.EncodeToString(priv.X.Bytes()),
		Y:  base64.RawURLEncoding.EncodeToString(priv.Y.Bytes()),
	}
}
