package app

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
)

const maxTLSCABundleSize = 1 << 20

func readTLSCABundle(path string) ([]byte, error) {
	unreadable := errors.New("tls_ca_file: configured CA bundle cannot be read")
	notRegular := errors.New("tls_ca_file: configured CA bundle must be a regular file")
	tooLarge := errors.New("tls_ca_file: configured CA bundle exceeds 1 MiB")
	path = ExpandPath(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, unreadable
	}
	if !info.Mode().IsRegular() {
		return nil, notRegular
	}
	// A path replaced by a FIFO between Stat and Open must not block the writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, unreadable
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, unreadable
	}
	if !info.Mode().IsRegular() {
		return nil, notRegular
	}
	if info.Size() > maxTLSCABundleSize {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTLSCABundleSize+1))
	if err != nil {
		return nil, unreadable
	}
	if len(data) > maxTLSCABundleSize {
		return nil, tooLarge
	}
	return data, nil
}

func decodeCACertificateBlock(data []byte) (*pem.Block, []byte) {
	begin, body, ok := bytes.Cut(data, []byte("\n"))
	if !ok || string(bytes.TrimRight(begin, " \t\r")) != "-----BEGIN CERTIFICATE-----" {
		return nil, nil
	}
	// Base64 contains no dash. The first dash after BEGIN must start its END
	// line; isolating that block prevents pem.Decode from skipping a bad block.
	endAt := bytes.IndexByte(body, '-')
	if endAt < 0 || (endAt > 0 && body[endAt-1] != '\n') {
		return nil, nil
	}
	end, remaining, _ := bytes.Cut(body[endAt:], []byte("\n"))
	if string(bytes.TrimRight(end, " \t\r")) != "-----END CERTIFICATE-----" {
		return nil, nil
	}
	block, unread := pem.Decode(data[:len(data)-len(remaining)])
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(unread) != 0 {
		return nil, nil
	}
	return block, remaining
}

// loadTLSRoots reads a strict PEM bundle without replacing the platform trust
// roots. CAs extend chain trust; self-signed leaves pin only that certificate.
// Normal certificate validity checks still apply, and rotation requires updating
// the bundle.
func loadTLSRoots(path string) (*x509.CertPool, string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, "", nil
	}
	data, err := readTLSCABundle(path)
	if err != nil {
		return nil, "", err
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
	for len(rest) > 0 {
		block, remaining := decodeCACertificateBlock(rest)
		if block == nil {
			return nil, "", errors.New("tls_ca_file: invalid PEM CERTIFICATE block")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, "", errors.New("tls_ca_file: bundle contains an invalid certificate")
		}
		if cert.IsCA {
			if cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
				return nil, "", errors.New("tls_ca_file: bundle contains a CA certificate without certificate-signing key usage")
			}
			roots.AddCert(cert)
		} else {
			// CheckSignatureFrom also requires CA constraints, which leaves lack.
			if !bytes.Equal(cert.RawSubject, cert.RawIssuer) || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
				return nil, "", errors.New("tls_ca_file: bundle contains a non-CA and non-self-signed certificate")
			}
			// Exact matches don't build a chain. Reject using the pin as an issuer,
			// even for legacy v1 certificates that Go can otherwise chain to.
			roots.AddCertWithConstraint(cert, func([]*x509.Certificate) error {
				return errors.New("a pinned leaf cannot issue certificates")
			})
		}
		_, _ = hash.Write(cert.Raw)
		rest = bytes.TrimSpace(remaining)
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
