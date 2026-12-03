package app

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"strings"
)

// loadTLSRoots reads a strict PEM certificate bundle and adds its CA certificates
// to a copy of the platform trust pool. The bundle never replaces public roots.
func loadTLSRoots(path string) (*x509.CertPool, string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, "", nil
	}
	data, err := os.ReadFile(ExpandPath(path))
	if err != nil {
		return nil, "", errors.New("tls_ca_file: configured CA bundle cannot be read")
	}
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil {
		return nil, "", errors.New("tls_ca_file: platform trust roots are unavailable")
	}

	rest := bytes.TrimSpace(data)
	if len(rest) == 0 {
		return nil, "", errors.New("tls_ca_file: PEM bundle is empty")
	}
	hash := sha256.New()
	certCount := 0
	for len(rest) > 0 {
		const begin = "-----BEGIN CERTIFICATE-----"
		if !bytes.HasPrefix(rest, []byte(begin)) {
			return nil, "", errors.New("tls_ca_file: expected a PEM CERTIFICATE block")
		}
		block, remaining := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, "", errors.New("tls_ca_file: invalid PEM CERTIFICATE block")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || (cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0) {
			return nil, "", errors.New("tls_ca_file: bundle contains a non-CA or invalid certificate")
		}
		roots.AddCert(cert)
		_, _ = hash.Write(cert.Raw)
		certCount++
		rest = bytes.TrimSpace(remaining)
	}
	if certCount == 0 {
		return nil, "", errors.New("tls_ca_file: PEM bundle contains no CA certificates")
	}
	return roots, hex.EncodeToString(hash.Sum(nil)), nil
}

func (u *UpstreamConfig) loadTLSRoots() error {
	if strings.TrimSpace(u.TLSCAFile) == "" {
		u.tlsRootCAs = nil
		u.tlsCAFingerprint = ""
		return nil
	}
	roots, fingerprint, err := loadTLSRoots(u.TLSCAFile)
	if err != nil {
		return err
	}
	u.tlsRootCAs = roots
	u.tlsCAFingerprint = fingerprint
	return nil
}

func lineTLSConfig(u UpstreamConfig) (*tls.Config, error) {
	roots := u.tlsRootCAs
	if u.TLSCAFile != "" && roots == nil {
		var err error
		roots, _, err = loadTLSRoots(u.TLSCAFile)
		if err != nil {
			return nil, err
		}
	}
	return &tls.Config{
		InsecureSkipVerify: u.TLSInsecureSkipVerify, //nolint:gosec // Explicit per-route configuration.
		ServerName:         u.TLSServerName,
		RootCAs:            roots,
	}, nil
}

func tlsRootsFingerprint(u UpstreamConfig) string {
	if u.tlsCAFingerprint != "" {
		return u.tlsCAFingerprint
	}
	if u.TLSCAFile == "" {
		return ""
	}
	_, fingerprint, err := loadTLSRoots(u.TLSCAFile)
	if err != nil {
		return "invalid"
	}
	return fingerprint
}
