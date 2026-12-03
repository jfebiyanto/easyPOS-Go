// Package secret menyimpan kredensial pihak ketiga terenkripsi AES-256-GCM.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"strings"
)

const prefix = "v1:"

// ParseKey membaca key base64 32 byte; string kosong berarti belum diatur.
func ParseKey(b64 string) ([]byte, error) {
	if b64 == "" {
		return nil, nil
	}
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(k) != 32 {
		return nil, errors.New("EASYPOS_SECRET_KEY harus 32 byte dalam base64")
	}
	return k, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("EASYPOS_SECRET_KEY belum diatur")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func Seal(key []byte, plain string) (string, error) {
	a, err := gcm(key)
	if err != nil {
		return "", err
	}
	return prefix + base64.StdEncoding.EncodeToString(a.Seal(nil, nil, []byte(plain), nil)), nil
}

func Open(key []byte, sealed string) (string, error) {
	a, err := gcm(key)
	if err != nil {
		return "", err
	}
	raw, ok := strings.CutPrefix(sealed, prefix)
	if !ok {
		return "", errors.New("format rahasia tidak dikenal")
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", err
	}
	out, err := a.Open(nil, nil, b, nil)
	return string(out), err
}
