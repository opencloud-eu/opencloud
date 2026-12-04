package command

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
)

func ensureOCMSigningKeyExists(path string) error {
	if path == "" {
		return errors.New("set OCM_HTTP_SIG_KEY_FILE to the signing key path")
	}
	err := validateOCMSigningKey(path)
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	dir := filepath.Dir(path)
	const keyDirectoryMode = 0o700
	err = os.MkdirAll(dir, keyDirectoryMode)
	if err != nil {
		return err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".httpsig-*.pem")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	err = pem.Encode(file, &pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err != nil {
		return err
	}
	err = file.Sync()
	if err != nil {
		return err
	}
	err = file.Close()
	if err != nil {
		return err
	}
	// The link publishes a complete file and preserves any key installed by another start.
	err = os.Link(file.Name(), path)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return validateOCMSigningKey(path)
}

func validateOCMSigningKey(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("OCM signing key must be a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return errors.New("OCM signing key must be a PKCS#8 Ed25519 PEM file")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if _, ok := key.(ed25519.PrivateKey); err != nil || !ok {
		return errors.New("OCM signing key must be a PKCS#8 Ed25519 PEM file")
	}
	return nil
}
