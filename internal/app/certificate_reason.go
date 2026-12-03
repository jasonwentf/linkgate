package app

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"time"
)

// CertificateErrorReason is a stable machine-readable explanation for TLS
// certificate validation failures. These values are part of probe and status JSON.
type CertificateErrorReason string

const (
	CertificateReasonHostnameMismatch   CertificateErrorReason = "tls_hostname_mismatch"
	CertificateReasonExpired            CertificateErrorReason = "tls_certificate_expired"
	CertificateReasonNotYetValid        CertificateErrorReason = "tls_certificate_not_yet_valid"
	CertificateReasonValidityInvalid    CertificateErrorReason = "tls_certificate_validity_invalid"
	CertificateReasonInvalid            CertificateErrorReason = "tls_certificate_invalid"
	CertificateReasonSelfSignedLeaf     CertificateErrorReason = "tls_self_signed_leaf"
	CertificateReasonUnknownAuthority   CertificateErrorReason = "tls_unknown_authority"
	CertificateReasonVerificationFailed CertificateErrorReason = "tls_certificate_verification_failed"
)

// certificateErrorReason classifies only facts represented by Go's typed
// verification errors. It does not affect trust or retry decisions.
func certificateErrorReason(err error) string {
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return string(CertificateReasonHostnameMismatch)
	}
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) {
		switch invalid.Reason {
		case x509.Expired:
			if invalid.Cert != nil {
				switch {
				case time.Now().Before(invalid.Cert.NotBefore):
					return string(CertificateReasonNotYetValid)
				case time.Now().After(invalid.Cert.NotAfter):
					return string(CertificateReasonExpired)
				}
			}
			return string(CertificateReasonValidityInvalid)
		default:
			return string(CertificateReasonInvalid)
		}
	}
	var unknown x509.UnknownAuthorityError
	if errors.As(err, &unknown) {
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) && len(verification.UnverifiedCertificates) > 0 && isSelfSignedLeaf(verification.UnverifiedCertificates[0]) {
			return string(CertificateReasonSelfSignedLeaf)
		}
		return string(CertificateReasonUnknownAuthority)
	}
	var verification *tls.CertificateVerificationError
	if errors.As(err, &verification) {
		return string(CertificateReasonVerificationFailed)
	}
	return ""
}

func isSelfSignedLeaf(cert *x509.Certificate) bool {
	return cert != nil && bytes.Equal(cert.RawSubject, cert.RawIssuer) &&
		cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) == nil
}

func certificateErrorSummary(reason string) string {
	if reason == "" {
		return ""
	}
	return "TLS certificate verification failed (" + reason + ")"
}
