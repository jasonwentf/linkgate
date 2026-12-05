package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// UpdateTrust describes what was actually verified, not whether installation is safe.
type UpdateTrust string

const (
	UpdateTrustSHA256         UpdateTrust = "sha256-only"
	UpdateTrustSigned         UpdateTrust = "ed25519"
	UpdateManifestName                    = "update-manifest.json"
	UpdateWindowsManifestName             = "update-manifest-windows-inno.json"
)

// Release packagers inject the public key only. An absent or malformed key trusts
// no signed Windows artifact; it cannot enable unsigned package execution.
var WindowsUpdateReleasePublicKey string

const WindowsUpdateReleaseKeyID = "windows-inno-v1"

func compiledUpdateManifestVerifier() UpdateManifestVerifier {
	key, err := base64.StdEncoding.Strict().DecodeString(WindowsUpdateReleasePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return UpdateManifestVerifier{}
	}
	return UpdateManifestVerifier{Keys: map[string]ed25519.PublicKey{WindowsUpdateReleaseKeyID: key}}
}

// UpdateManifest v1 signs the compact encoding/json encoding of these fields in
// declaration order, with Signature omitted. Assets retain their listed order.
// There is no map, floating point, URL or platform command in the signed payload.
// A listed but unavailable/invalid manifest MUST NOT fall back to SHA256-only.
type UpdateManifest struct {
	SchemaVersion  int                   `json:"schema_version"`
	Release        string                `json:"release"`
	Version        string                `json:"version"`
	MinimumVersion string                `json:"minimum_version"`
	Assets         []UpdateManifestAsset `json:"assets"`
	KeyID          string                `json:"key_id"`
	Signature      string                `json:"signature,omitempty"`
}

type UpdateManifestAsset struct {
	Channel UpdateChannel `json:"channel"`
	GOOS    string        `json:"os"`
	GOARCH  string        `json:"arch"`
	Name    string        `json:"name"`
	Size    int64         `json:"size"`
	SHA256  string        `json:"sha256"`
}

// UpdateManifestVerifier keys are supplied by the compiled application, never by
// an HTTP caller or the downloaded manifest. Empty keys deliberately trust no signer.
// Release-key provisioning and the signing pipeline are separate release work.
type UpdateManifestVerifier struct {
	Keys          map[string]ed25519.PublicKey
	RequireSigned bool
}

func UpdateManifestSigningBytes(manifest UpdateManifest) ([]byte, error) {
	manifest.Signature = ""
	return json.Marshal(manifest)
}

func (v UpdateManifestVerifier) Verify(data []byte, candidate UpdateCandidate, current string) (string, error) {
	if candidate.validate() != nil {
		return "", updateFailure("candidate")
	}
	if int64(len(data)) > updateMaxMetadataSize {
		return "", updateFailure("manifest")
	}
	var manifest UpdateManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || decoder.Decode(new(any)) != io.EOF {
		return "", updateFailure("manifest")
	}
	key := v.Keys[manifest.KeyID]
	signature, err := base64.StdEncoding.Strict().DecodeString(manifest.Signature)
	payload, marshalErr := UpdateManifestSigningBytes(manifest)
	if err != nil || marshalErr != nil || len(key) != ed25519.PublicKeySize ||
		!ed25519.Verify(key, payload, signature) {
		return "", updateFailure("signature")
	}
	minimum := updateStableVersion.FindStringSubmatch(manifest.MinimumVersion)
	local := updateLocalVersion.FindStringSubmatch(current)
	if manifest.SchemaVersion != 1 || manifest.Release != candidate.Release ||
		manifest.Version != candidate.Version || minimum == nil || local == nil || len(manifest.Assets) == 0 {
		return "", updateFailure("manifest")
	}
	if compareUpdateVersion(local, minimum) < 0 ||
		compareUpdateVersion(local, minimum) == 0 && local[4] != "" {
		return "", updateFailure("minimum_version")
	}
	if compareUpdateVersion(minimum, updateStableVersion.FindStringSubmatch(candidate.Version)) > 0 {
		return "", updateFailure("manifest")
	}
	found := false
	seen := make(map[string]bool)
	for _, asset := range manifest.Assets {
		name, _ := updateTarget(asset.Channel, asset.GOOS, asset.GOARCH, manifest.Version)
		identity := string(asset.Channel) + "/" + asset.GOOS + "/" + asset.GOARCH
		if seen[identity] || name == "" || asset.Name != name || asset.Size <= 0 ||
			asset.Size > updateMaxAssetSize || !validUpdateDigest(asset.SHA256) {
			return "", updateFailure("manifest")
		}
		seen[identity] = true
		if asset.Channel == candidate.Channel && asset.GOOS == candidate.GOOS && asset.GOARCH == candidate.GOARCH {
			if asset.Name != candidate.AssetName || asset.Size != candidate.Size || asset.SHA256 != candidate.SHA256 {
				return "", updateFailure("manifest")
			}
			found = true
		}
	}
	if !found {
		return "", updateFailure("manifest")
	}
	return manifest.MinimumVersion, nil
}

// VerifyWindowsUpdateManifest checks the compiled publisher key again immediately
// before execution; the journal's trust field alone is not proof of a signature.
func VerifyWindowsUpdateManifest(update VerifiedUpdate, current string) error {
	if update.Candidate.Channel != UpdateWindowsInno || update.Candidate.Trust != UpdateTrustSigned {
		return updateFailure("signature_required")
	}
	verifier := compiledUpdateManifestVerifier()
	for _, name := range []string{UpdateWindowsManifestName, UpdateManifestName} {
		file, err := os.Open(filepath.Join(update.Directory, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return updateFailure("manifest")
		}
		data, err := io.ReadAll(io.LimitReader(file, updateMaxMetadataSize+1))
		file.Close()
		if err != nil {
			return updateFailure("manifest")
		}
		minimum, err := verifier.Verify(data, update.Candidate, current)
		if err != nil {
			return err
		}
		if minimum != update.Candidate.MinimumVersion {
			return updateFailure("manifest")
		}
		return nil
	}
	return updateFailure("signature_required")
}

func validUpdateDigest(digest string) bool {
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// UpdateFailure is safe to expose in events/API responses. Never wrap transport,
// filesystem or platform errors: those can contain credentials and local addresses.
type UpdateFailure struct {
	Kind    string     `json:"kind"`
	RetryAt *time.Time `json:"retry_at,omitempty"`
}

// Error returns only a fixed classifier, never an untrusted error or URL.
func (e *UpdateFailure) Error() string { return "update: " + e.Kind }

func updateFailure(kind string) *UpdateFailure { return &UpdateFailure{Kind: kind} }

func updateFailureKind(err error) string {
	var failure *UpdateFailure
	if errors.As(err, &failure) {
		return failure.Kind
	}
	return "internal"
}
