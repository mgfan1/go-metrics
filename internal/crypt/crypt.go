// Package crypt шифрует тела запросов агента ключом AES-256-GCM, который передаётся зашифрованным RSA-OAEP.
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

// Header называет заголовок запроса с ключом AES, зашифрованным публичным ключом сервера, в base64.
const Header = "X-Encrypted-Key"

const keySize = 32

// LoadPublicKey читает публичный ключ RSA из PEM-файла: PKIX, PKCS #1 или сертификат X.509.
func LoadPublicKey(path string) (*rsa.PublicKey, error) {
	block, err := readPEM(path)
	if err != nil {
		return nil, err
	}

	key, err := parsePublicKey(block)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	pub, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%s: ключ не RSA", path)
	}
	return pub, nil
}

// LoadPrivateKey читает приватный ключ RSA из PEM-файла: PKCS #1 или PKCS #8.
func LoadPrivateKey(path string) (*rsa.PrivateKey, error) {
	block, err := readPEM(path)
	if err != nil {
		return nil, err
	}

	key, err := parsePrivateKey(block)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	priv, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: ключ не RSA", path)
	}
	return priv, nil
}

func readPEM(path string) (*pem.Block, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%s: в файле нет PEM-блока", path)
	}
	return block, nil
}

func parsePublicKey(block *pem.Block) (any, error) {
	switch block.Type {
	case "PUBLIC KEY":
		return x509.ParsePKIXPublicKey(block.Bytes)
	case "RSA PUBLIC KEY":
		return x509.ParsePKCS1PublicKey(block.Bytes)
	case "CERTIFICATE":
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		return cert.PublicKey, nil
	}
	return nil, fmt.Errorf("блок %q не содержит публичный ключ", block.Type)
}

func parsePrivateKey(block *pem.Block) (any, error) {
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		return x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	return nil, fmt.Errorf("блок %q не содержит приватный ключ", block.Type)
}

// Encrypt шифрует plain новым ключом AES и возвращает этот ключ, зашифрованный pub, в base64 и зашифрованное тело.
func Encrypt(pub *rsa.PublicKey, plain []byte) (string, []byte, error) {
	if pub == nil {
		return "", nil, errors.New("нет публичного ключа")
	}

	key := make([]byte, keySize)
	rand.Read(key) // с Go 1.24 Read не возвращает ошибку

	sealedKey, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, key, nil)
	if err != nil {
		return "", nil, err
	}

	aead, err := newAEAD(key)
	if err != nil {
		return "", nil, err
	}

	return base64.StdEncoding.EncodeToString(sealedKey), aead.Seal(nil, nil, plain, nil), nil
}

// Decrypt расшифровывает тело из Encrypt ключом из заголовка Header.
func Decrypt(priv *rsa.PrivateKey, sealedKey string, body []byte) ([]byte, error) {
	if priv == nil {
		return nil, errors.New("нет приватного ключа")
	}

	encrypted, err := base64.StdEncoding.DecodeString(sealedKey)
	if err != nil {
		return nil, fmt.Errorf("ключ не в base64: %w", err)
	}

	key, err := rsa.DecryptOAEP(sha256.New(), nil, priv, encrypted, nil)
	if err != nil {
		return nil, err
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("ключ AES длиной %d байт, нужен %d", len(key), keySize)
	}

	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}

	return aead.Open(nil, nil, body, nil)
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
