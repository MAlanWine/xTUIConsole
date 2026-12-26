package xconf

import (
	"crypto/ecdh"
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

func equalFold(a, b string) bool { return strings.EqualFold(a, b) }

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return b
}

// NewUUID returns a random version 4 UUID.
func NewUUID() string {
	b := randBytes(16)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// NewShortID returns a random 8 byte REALITY shortId.
func NewShortID() string { return hex.EncodeToString(randBytes(8)) }

// NewPassword returns a random URL-safe password.
func NewPassword() string { return base64.RawURLEncoding.EncodeToString(randBytes(18)) }

// NewSSPassword returns a key of the right shape for a shadowsocks method.
func NewSSPassword(method string) string {
	switch {
	case strings.HasPrefix(method, "2022-") && strings.Contains(method, "aes-128"):
		return base64.StdEncoding.EncodeToString(randBytes(16))
	case strings.HasPrefix(method, "2022-"):
		return base64.StdEncoding.EncodeToString(randBytes(32))
	}
	return NewPassword()
}

// NewX25519 returns a REALITY key pair in xray's encoding.
func NewX25519() (private, public string) {
	b := randBytes(32)
	// Clamp like "xray x25519" does, so both tools print the same private key.
	b[0] &= 248
	b[31] = b[31]&127 | 64
	private = base64.RawURLEncoding.EncodeToString(b)
	public, _ = X25519Public(private)
	return
}

// X25519Public derives the public key ("password") of a REALITY private key.
func X25519Public(private string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(private, "="))
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// MLDSA65Verify derives the client side mldsa65Verify from a server seed.
func MLDSA65Verify(seed string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(seed)
	if err != nil {
		return "", err
	}
	k, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), b)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// NewVLESSDecryption returns a VLESS Encryption server string (X25519 auth).
func NewVLESSDecryption() string {
	priv, _ := NewX25519()
	return "mlkem768x25519plus.native.600s." + priv
}

// VLESSEncryption derives the client "encryption" string from a server
// "decryption" string by replacing each private key with its public half.
func VLESSEncryption(decryption string) (string, error) {
	if decryption == "" || decryption == "none" {
		return "none", nil
	}
	parts := strings.Split(decryption, ".")
	if len(parts) < 4 || parts[0] != "mlkem768x25519plus" {
		return "", errors.New("unsupported VLESS decryption")
	}
	out := []string{parts[0], parts[1], "0rtt"}
	if parts[2] == "0s" || parts[2] == "0" {
		out[2] = "1rtt"
	}
	for _, p := range parts[3:] {
		if len(p) < 20 { // padding segment, private to the server
			continue
		}
		b, err := base64.RawURLEncoding.DecodeString(p)
		if err != nil {
			return "", err
		}
		switch len(b) {
		case 32:
			pub, err := X25519Public(p)
			if err != nil {
				return "", err
			}
			out = append(out, pub)
		case 64:
			k, err := mlkem.NewDecapsulationKey768(b)
			if err != nil {
				return "", err
			}
			out = append(out, base64.RawURLEncoding.EncodeToString(k.EncapsulationKey().Bytes()))
		default:
			return "", errors.New("unexpected VLESS decryption key length")
		}
	}
	return strings.Join(out, "."), nil
}
