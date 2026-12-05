// Command signupdate signs the exact Windows installer that passed release smoke tests.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"linkgate/internal/app"
)

var stable = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func sign(installer, version, minimum, public, seed string) error {
	name := "Linkgate-Setup-" + version + "-win64.exe"
	if !stable.MatchString(version) || !stable.MatchString(minimum) || filepath.Base(installer) != name {
		return errors.New("stable version and canonical Windows installer filename required")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return errors.New("invalid signing seed configuration")
	}
	defer clear(raw)
	private := ed25519.NewKeyFromSeed(raw)
	defer clear(private)
	expected, err := base64.StdEncoding.Strict().DecodeString(public)
	if err != nil || subtle.ConstantTimeCompare(expected, private.Public().(ed25519.PublicKey)) != 1 {
		return errors.New("signer does not match the compiled public key")
	}
	file, err := os.Open(installer)
	if err != nil {
		return errors.New("cannot read verified installer")
	}
	defer file.Close()
	digest := sha256.New()
	size, err := io.Copy(digest, io.LimitReader(file, (256<<20)+1))
	if err != nil || size <= 0 || size > 256<<20 {
		return errors.New("invalid installer size")
	}
	hash := hex.EncodeToString(digest.Sum(nil))
	m := app.UpdateManifest{SchemaVersion: 1, Release: "v" + version, Version: version, MinimumVersion: minimum, KeyID: app.WindowsUpdateReleaseKeyID,
		Assets: []app.UpdateManifestAsset{{Channel: app.UpdateWindowsInno, GOOS: "windows", GOARCH: "amd64", Name: name, Size: size, SHA256: hash}}}
	payload, err := app.UpdateManifestSigningBytes(m)
	if err != nil {
		return errors.New("cannot encode signing payload")
	}
	m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, payload))
	data, err := json.Marshal(m)
	if err != nil {
		return errors.New("cannot encode signed manifest")
	}
	verifier := app.UpdateManifestVerifier{Keys: map[string]ed25519.PublicKey{m.KeyID: expected}}
	candidate := app.UpdateCandidate{Release: m.Release, Version: version, Channel: app.UpdateWindowsInno, GOOS: "windows", GOARCH: "amd64", AssetName: name, Size: size, SHA256: hash, Trust: app.UpdateTrustSHA256}
	if _, err = verifier.Verify(data, candidate, minimum); err != nil {
		return errors.New("signed manifest failed self-verification")
	}
	if os.WriteFile(filepath.Join(filepath.Dir(installer), app.UpdateWindowsManifestName), data, 0644) != nil {
		return errors.New("cannot write signed manifest")
	}
	return nil
}

func main() {
	installer := flag.String("installer", "", "path to released Windows setup executable")
	version := flag.String("version", "", "stable release version")
	minimum := flag.String("minimum", "", "minimum supported updater version")
	flag.Parse()
	if err := sign(*installer, *version, *minimum, os.Getenv("LINKGATE_UPDATE_PUBLIC_KEY"), os.Getenv("LINKGATE_UPDATE_SIGNING_SEED")); err != nil {
		fmt.Fprintln(os.Stderr, "signupdate:", err)
		os.Exit(1)
	}
}
