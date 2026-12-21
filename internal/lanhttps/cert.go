package lanhttps

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Publish the pair together. An existing directory, even if incomplete, must
// never cause a new trust root to be silently issued on restart.
func createCA(dataDir string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	ca := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "TRANSFER.EXE LAN CA"},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(10, 0, 0),
		BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dataDir, ".lan-tls-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "ca.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dataDir, "lan-tls"))
}

func loadCA(dataDir string) (*tls.Certificate, error) {
	dir := filepath.Join(dataDir, "lan-tls")
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := createCA(dataDir); err != nil {
			return nil, err
		}
		info, err = os.Lstat(dir)
	}
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("unsafe LAN CA directory")
	}
	for _, name := range []string{"ca.crt", "ca.key"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 ||
			(name == "ca.key" && runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, errors.New("missing or unsafe LAN CA file")
		}
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || !ca.IsCA || ca.CheckSignatureFrom(ca) != nil ||
		time.Now().Before(ca.NotBefore) || !time.Now().Before(ca.NotAfter) {
		return nil, errors.New("invalid or expired LAN CA")
	}
	pair.Leaf = ca
	return &pair, nil
}

func issue(ca *tls.Certificate, ip netip.Addr, now time.Time) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	end := now.Add(90 * 24 * time.Hour)
	if end.After(ca.Leaf.NotAfter) {
		end = ca.Leaf.NotAfter
	}
	leaf := &x509.Certificate{
		Subject:   pkix.Name{CommonName: ip.String()},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: end,
		IPAddresses: []net.IP{ip.AsSlice()},
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca.Leaf, &key.PublicKey, ca.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// TLSConfig keeps short-lived server keys only in memory. Renew on handshake
// so that an always-on container does not require a scheduled restart.
func TLSConfig(dataDir string, ip netip.Addr) (*tls.Config, error) {
	if !ip.Is4() || !ip.IsPrivate() {
		return nil, errors.New("LAN certificate requires a private IPv4 address")
	}
	ca, err := loadCA(dataDir)
	if err != nil {
		return nil, err
	}
	cert, err := issue(ca, ip, time.Now())
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			mu.Lock()
			defer mu.Unlock()
			now := time.Now()
			if !now.Before(ca.Leaf.NotAfter) {
				return nil, errors.New("LAN CA expired")
			}
			if cert.Leaf.NotAfter.Before(ca.Leaf.NotAfter) && now.Add(7*24*time.Hour).After(cert.Leaf.NotAfter) {
				fresh, err := issue(ca, ip, now)
				if err != nil {
					return nil, err
				}
				cert = fresh
			}
			return cert, nil
		},
	}, nil
}
