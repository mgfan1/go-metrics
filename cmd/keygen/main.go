// Утилита keygen создаёт пару ключей RSA: private.pem для сервера и public.pem для агента.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var errUsage = errors.New("неверные аргументы")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if !errors.Is(err, errUsage) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	bits := fs.Int("bits", 2048, "длина ключа в битах")
	dir := fs.String("out", ".", "каталог для private.pem и public.pem")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}

	key, err := rsa.GenerateKey(rand.Reader, *bits)
	if err != nil {
		return err
	}

	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}

	privPath := filepath.Join(*dir, "private.pem")
	pubPath := filepath.Join(*dir, "public.pem")

	if err := writePEM(privPath, "PRIVATE KEY", priv, 0o600); err != nil {
		return err
	}
	if err := writePEM(pubPath, "PUBLIC KEY", pub, 0o644); err != nil {
		_ = os.Remove(privPath)
		return err
	}

	fmt.Fprintf(out, "приватный ключ для сервера: %s\nпубличный ключ для агента: %s\n", privPath, pubPath)
	return nil
}

func writePEM(path, blockType string, der []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s уже существует, ключи не перезаписываю", path)
	}
	if err != nil {
		return err
	}

	err = pem.Encode(f, &pem.Block{Type: blockType, Bytes: der})
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
