package legacy

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

var (
	encMagic           = []byte("LINYAN1\x00")
	ErrWrongPassphrase = errors.New("legacy: decryption failed (wrong passphrase or corrupted archive)")
	ErrBadArchive      = errors.New("legacy: invalid or unsupported archive header")
)

const (
	encVersion   byte   = 1
	saltSize            = 32
	argonTime    uint32 = 2
	argonMemory  uint32 = 64 * 1024 // 64 MiB
	argonThreads uint8  = 2
	argonKeyLen  uint32 = chacha20poly1305.KeySize
)

func deriveKey(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
}

// isEncrypted checks whether raw starts with the LINYAN1 authenticated-encryption header.
func isEncrypted(raw []byte) bool {
	return len(raw) >= len(encMagic)+1 && bytes.Equal(raw[:len(encMagic)], encMagic)
}

// encryptPayload wraps a plaintext ZIP byte slice using Argon2id + XChaCha20-Poly1305 AEAD.
func encryptPayload(plaintext []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return plaintext, nil
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	key := deriveKey(passphrase, salt)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 0, len(encMagic)+1+saltSize+chacha20poly1305.NonceSizeX)
	header = append(header, encMagic...)
	header = append(header, encVersion)
	header = append(header, salt...)
	header = append(header, nonce...)

	ciphertext := aead.Seal(nil, nonce, plaintext, header)
	out := make([]byte, 0, len(header)+len(ciphertext))
	out = append(out, header...)
	out = append(out, ciphertext...)
	return out, nil
}

// decryptPayload verifies the header & AEAD tag before returning the plaintext ZIP.
func decryptPayload(raw []byte, passphrase string) ([]byte, error) {
	if !isEncrypted(raw) {
		return raw, nil
	}
	if passphrase == "" {
		return nil, ErrWrongPassphrase
	}
	minLen := len(encMagic) + 1 + saltSize + chacha20poly1305.NonceSizeX + 16
	if len(raw) < minLen {
		return nil, ErrBadArchive
	}
	ver := raw[len(encMagic)]
	if ver != encVersion {
		return nil, fmt.Errorf("%w: unsupported encryption version %d", ErrBadArchive, ver)
	}
	headerEnd := len(encMagic) + 1 + saltSize + chacha20poly1305.NonceSizeX
	header := raw[:headerEnd]
	salt := raw[len(encMagic)+1 : len(encMagic)+1+saltSize]
	nonce := raw[len(encMagic)+1+saltSize : headerEnd]
	ciphertext := raw[headerEnd:]

	key := deriveKey(passphrase, salt)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, ciphertext, header)
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	return plain, nil
}
