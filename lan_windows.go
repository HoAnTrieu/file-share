package main

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"transfer/internal/lanhttps"
)

func savedLAN(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "lan-https.url"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveLAN(dir, url string) error {
	if _, err := lanhttps.Parse(url); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".https-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(url)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "lan-https.url"))
}

// Re-encode only the public certificate. Never open the key directory in Explorer.
func exportCA(dir, out string) error {
	b, err := os.ReadFile(filepath.Join(dir, "lan-tls", "ca.crt"))
	if err != nil {
		return err
	}
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return errors.New("invalid public CA")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !cert.IsCA || cert.CheckSignatureFrom(cert) != nil {
		return errors.New("invalid public CA")
	}
	return os.WriteFile(filepath.Join(out, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0644)
}

func revealCA(dir string) error {
	out, err := os.MkdirTemp("", "TRANSFER-Public-CA-")
	if err != nil {
		return err
	}
	if err := exportCA(dir, out); err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), out)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
