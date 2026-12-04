package pqc

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

var (
	blobMagic  = []byte("MMHYB1\x00")
	aeadInfo   = []byte("micromail-hybrid-x25519-mlkem768-xchacha20poly1305-v1")
	sigContext = []byte("micromail-hybrid-ed25519-mldsa65-v1")
)

type storedKeys struct {
	X25519Seed   string `json:"x25519_seed"`
	MLKEM768Seed string `json:"mlkem768_seed"`
	Ed25519Seed  string `json:"ed25519_seed"`
	MLDSA65Seed  string `json:"mldsa65_seed"`
}

// Keyring holds hybrid post-quantum + classical keys for encryption at rest and signatures:
//   - Key Encapsulation / Encryption: X25519 + ML-KEM-768 (FIPS 203) -> HKDF-SHA256 -> XChaCha20-Poly1305
//   - Digital Signatures: Ed25519 + ML-DSA-65 (FIPS 204)
type Keyring struct {
	x25519Priv  *ecdh.PrivateKey
	x25519Pub   *ecdh.PublicKey
	mlkemPriv   *mlkem.DecapsulationKey768
	mlkemPub    *mlkem.EncapsulationKey768
	edPriv      ed25519.PrivateKey
	edPub       ed25519.PublicKey
	mldsaPriv   *mldsa65.PrivateKey
	mldsaPub    *mldsa65.PublicKey
}

func LoadOrGenerateKeyring(dataDir string) (*Keyring, error) {
	keysDir := filepath.Join(dataDir, "keys")
	if err := os.MkdirAll(keysDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create keys dir: %w", err)
	}
	keyPath := filepath.Join(keysDir, "hybrid_keyring.json")

	var sk storedKeys
	if raw, err := os.ReadFile(keyPath); err == nil {
		if err := json.Unmarshal(raw, &sk); err != nil {
			return nil, fmt.Errorf("failed to parse hybrid keyring: %w", err)
		}
	} else if os.IsNotExist(err) {
		xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		mkDK, err := mlkem.GenerateKey768()
		if err != nil {
			return nil, err
		}
		edSeed := make([]byte, ed25519.SeedSize)
		if _, err := io.ReadFull(rand.Reader, edSeed); err != nil {
			return nil, err
		}
		dsaSeed := make([]byte, mldsa65.SeedSize)
		if _, err := io.ReadFull(rand.Reader, dsaSeed); err != nil {
			return nil, err
		}

		sk = storedKeys{
			X25519Seed:   base64.StdEncoding.EncodeToString(xPriv.Bytes()),
			MLKEM768Seed: base64.StdEncoding.EncodeToString(mkDK.Bytes()),
			Ed25519Seed:  base64.StdEncoding.EncodeToString(edSeed),
			MLDSA65Seed:  base64.StdEncoding.EncodeToString(dsaSeed),
		}
		encoded, _ := json.MarshalIndent(sk, "", "  ")
		if err := os.WriteFile(keyPath, encoded, 0600); err != nil {
			return nil, fmt.Errorf("failed to persist hybrid keyring: %w", err)
		}
	} else {
		return nil, err
	}

	xBytes, err := base64.StdEncoding.DecodeString(sk.X25519Seed)
	if err != nil {
		return nil, err
	}
	xPriv, err := ecdh.X25519().NewPrivateKey(xBytes)
	if err != nil {
		return nil, err
	}

	mkBytes, err := base64.StdEncoding.DecodeString(sk.MLKEM768Seed)
	if err != nil {
		return nil, err
	}
	mkDK, err := mlkem.NewDecapsulationKey768(mkBytes)
	if err != nil {
		return nil, err
	}

	edBytes, err := base64.StdEncoding.DecodeString(sk.Ed25519Seed)
	if err != nil || len(edBytes) != ed25519.SeedSize {
		return nil, errors.New("invalid ed25519 seed")
	}
	edPriv := ed25519.NewKeyFromSeed(edBytes)

	dsaBytes, err := base64.StdEncoding.DecodeString(sk.MLDSA65Seed)
	if err != nil || len(dsaBytes) != mldsa65.SeedSize {
		return nil, errors.New("invalid mldsa65 seed")
	}
	var dsaSeedArr [mldsa65.SeedSize]byte
	copy(dsaSeedArr[:], dsaBytes)
	dsaPub, dsaPriv := mldsa65.NewKeyFromSeed(&dsaSeedArr)

	return &Keyring{
		x25519Priv: xPriv,
		x25519Pub:  xPriv.PublicKey(),
		mlkemPriv:  mkDK,
		mlkemPub:   mkDK.EncapsulationKey(),
		edPriv:     edPriv,
		edPub:      edPriv.Public().(ed25519.PublicKey),
		mldsaPriv:  dsaPriv,
		mldsaPub:   dsaPub,
	}, nil
}

// Encrypt seals plaintext using hybrid X25519 + ML-KEM-768 key encapsulation
// combined via HKDF-SHA256 into an XChaCha20-Poly1305 AEAD key.
func (k *Keyring) Encrypt(plaintext []byte) ([]byte, error) {
	if k == nil {
		return plaintext, nil
	}

	// 1. Classical X25519 ephemeral ECDH
	ephX, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ssX25519, err := ephX.ECDH(k.x25519Pub)
	if err != nil {
		return nil, err
	}

	// 2. Post-quantum ML-KEM-768 encapsulation
	ssMLKEM, kemCT := k.mlkemPub.Encapsulate()

	// 3. Combine both shared secrets with HKDF-SHA256
	key, err := deriveHybridKey(ssX25519, ssMLKEM, ephX.PublicKey().Bytes(), kemCT)
	if err != nil {
		return nil, err
	}

	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	ephPubBytes := ephX.PublicKey().Bytes()
	out := make([]byte, 0, len(blobMagic)+len(ephPubBytes)+len(kemCT)+len(nonce)+len(plaintext)+aead.Overhead())
	out = append(out, blobMagic...)
	out = append(out, ephPubBytes...)
	out = append(out, kemCT...)
	out = append(out, nonce...)
	out = aead.Seal(out, nonce, plaintext, blobMagic)
	return out, nil
}

// IsEncrypted reports whether data carries the hybrid encryption envelope header.
func IsEncrypted(data []byte) bool {
	return bytes.HasPrefix(data, blobMagic)
}

// Decrypt unseals hybrid-encrypted data. If data does not start with the
// hybrid magic header (e.g. legacy unencrypted blobs), it is returned unchanged.
func (k *Keyring) Decrypt(data []byte) ([]byte, error) {
	if !IsEncrypted(data) {
		return data, nil
	}
	if k == nil {
		return nil, errors.New("cannot decrypt hybrid blob without keyring")
	}

	const xPubLen = 32
	minLen := len(blobMagic) + xPubLen + mlkem.CiphertextSize768 + chacha20poly1305.NonceSizeX
	if len(data) < minLen {
		return nil, errors.New("corrupted hybrid blob: truncated header")
	}

	pos := len(blobMagic)
	ephPubBytes := data[pos : pos+xPubLen]
	pos += xPubLen
	kemCT := data[pos : pos+mlkem.CiphertextSize768]
	pos += mlkem.CiphertextSize768
	nonce := data[pos : pos+chacha20poly1305.NonceSizeX]
	pos += chacha20poly1305.NonceSizeX
	ciphertext := data[pos:]

	ephPub, err := ecdh.X25519().NewPublicKey(ephPubBytes)
	if err != nil {
		return nil, err
	}
	ssX25519, err := k.x25519Priv.ECDH(ephPub)
	if err != nil {
		return nil, err
	}
	ssMLKEM, err := k.mlkemPriv.Decapsulate(kemCT)
	if err != nil {
		return nil, err
	}

	key, err := deriveHybridKey(ssX25519, ssMLKEM, ephPubBytes, kemCT)
	if err != nil {
		return nil, err
	}

	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}

	return aead.Open(nil, nonce, ciphertext, blobMagic)
}

func deriveHybridKey(ssX25519, ssMLKEM, ephPub, kemCT []byte) ([]byte, error) {
	ikm := make([]byte, 0, len(ssX25519)+len(ssMLKEM))
	ikm = append(ikm, ssX25519...)
	ikm = append(ikm, ssMLKEM...)

	saltHash := sha256.New()
	saltHash.Write(ephPub)
	saltHash.Write(kemCT)
	salt := saltHash.Sum(nil)

	r := hkdf.New(sha256.New, ikm, salt, aeadInfo)
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

// Sign produces a hybrid signature combining classical Ed25519 and post-quantum ML-DSA-65.
func (k *Keyring) Sign(msg []byte) (string, error) {
	if k == nil {
		return "", errors.New("keyring is nil")
	}

	digest := sha256.Sum256(msg)
	edSig := ed25519.Sign(k.edPriv, digest[:])

	dsaSig := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(k.mldsaPriv, digest[:], sigContext, false, dsaSig); err != nil {
		return "", fmt.Errorf("mldsa65 sign failed: %w", err)
	}

	return fmt.Sprintf("v1.%s.%s",
		base64.RawURLEncoding.EncodeToString(edSig),
		base64.RawURLEncoding.EncodeToString(dsaSig),
	), nil
}

// Verify checks a hybrid signature and succeeds ONLY if BOTH Ed25519 and ML-DSA-65 are valid.
func (k *Keyring) Verify(msg []byte, sigStr string) bool {
	if k == nil {
		return false
	}
	parts := strings.Split(strings.TrimSpace(sigStr), ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return false
	}

	edSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(edSig) != ed25519.SignatureSize {
		return false
	}
	dsaSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(dsaSig) != mldsa65.SignatureSize {
		return false
	}

	digest := sha256.Sum256(msg)
	if !ed25519.Verify(k.edPub, digest[:], edSig) {
		return false
	}
	return mldsa65.Verify(k.mldsaPub, digest[:], sigContext, dsaSig)
}

const stringPrefix = "MMHYB1:"

// EncryptString seals a UTF-8 string with X25519 + ML-KEM-768 + XChaCha20-Poly1305
// and returns a prefixed base64 representation safe for TEXT columns.
func (k *Keyring) EncryptString(plaintext string) (string, error) {
	if k == nil || plaintext == "" || strings.HasPrefix(plaintext, stringPrefix) {
		return plaintext, nil
	}
	sealed, err := k.Encrypt([]byte(plaintext))
	if err != nil {
		return "", err
	}
	return stringPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptString unseals a string produced by EncryptString. Legacy plaintext values
// without the MMHYB1: prefix are returned unchanged.
func (k *Keyring) DecryptString(val string) (string, error) {
	if !strings.HasPrefix(val, stringPrefix) {
		return val, nil
	}
	if k == nil {
		return "", errors.New("cannot decrypt hybrid string without keyring")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(val, stringPrefix))
	if err != nil {
		return "", err
	}
	plain, err := k.Decrypt(raw)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
