// Package hostkey loads, generates and describes SSH host keys.
package hostkey

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Info describes a host key file.
type Info struct {
	Path   string
	Type   string
	Bits   int
	SHA256 string
	MD5    string // colon separated lower-case hex
}

// Load parses a private key file (PKCS#1, PKCS#8, OpenSSH, DSA PEM).
func Load(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return s, nil
}

// Generate creates a key of kind "rsa" (default 3072 bits), "ed25519" or
// "ecdsa" (256/384/521, default 256) and returns it as an OpenSSH PEM.
func Generate(kind string, bits int) ([]byte, error) {
	var key crypto.PrivateKey
	switch strings.ToLower(kind) {
	case "", "rsa":
		if bits == 0 {
			bits = 3072
		}
		if bits < 2048 {
			return nil, fmt.Errorf("rsa key size %d too small (minimum 2048)", bits)
		}
		k, err := rsa.GenerateKey(rand.Reader, bits)
		if err != nil {
			return nil, err
		}
		key = k
	case "ed25519":
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		key = k
	case "ecdsa":
		var curve elliptic.Curve
		switch bits {
		case 0, 256:
			curve = elliptic.P256()
		case 384:
			curve = elliptic.P384()
		case 521:
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("unsupported ecdsa size %d (use 256, 384 or 521)", bits)
		}
		k, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			return nil, err
		}
		key = k
	default:
		return nil, fmt.Errorf("unsupported key type %q", kind)
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(block), nil
}

// WriteFile writes a key with mode 0600, creating the directory if needed.
func WriteFile(path string, pemBytes []byte) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, pemBytes, 0o600)
}

// Describe loads the key at path and returns its type, size and fingerprints.
func Describe(path string) (Info, error) {
	s, err := Load(path)
	if err != nil {
		return Info{}, err
	}
	pub := s.PublicKey()
	sum := md5.Sum(pub.Marshal())
	h := hex.EncodeToString(sum[:])
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return Info{
		Path:   path,
		Type:   pub.Type(),
		Bits:   bitsOf(pub),
		SHA256: ssh.FingerprintSHA256(pub),
		MD5:    strings.Join(parts, ":"),
	}, nil
}

func bitsOf(pub ssh.PublicKey) int {
	cp, ok := pub.(ssh.CryptoPublicKey)
	if !ok {
		return 0
	}
	switch k := cp.CryptoPublicKey().(type) {
	case *rsa.PublicKey:
		return k.N.BitLen()
	case *ecdsa.PublicKey:
		return k.Curve.Params().BitSize
	case ed25519.PublicKey:
		return 256
	default:
		if strings.Contains(pub.Type(), "dss") {
			return 1024
		}
	}
	return 0
}
