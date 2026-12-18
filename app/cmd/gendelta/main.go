package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/updater"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = runKeygen(os.Args[2:])
	case "sign":
		err = runSign(os.Args[2:])
	case "diff":
		err = runDiff(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "[gendelta] %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: gendelta <keygen|sign|diff> [flags]")
}

func runKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	outPriv := fs.String("out-priv", "", "Private key output path (0600, keep out of Git)")
	outPub := fs.String("out-pub", "", "Public key output path (safe to commit)")
	force := fs.Bool("force", false, "Overwrite existing key files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*force {
		if *outPriv != "" {
			if _, err := os.Stat(*outPriv); err == nil {
				return fmt.Errorf("private key already exists at %s (pass -force to overwrite)", *outPriv)
			}
		}
	}
	pub, priv, err := updater.GenerateSigningKeyPair()
	if err != nil {
		return err
	}
	if *outPriv != "" {
		if err := os.MkdirAll(filepath.Dir(*outPriv), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(*outPriv, []byte(priv+"\n"), 0o600); err != nil {
			return err
		}
	}
	if *outPub != "" {
		if err := os.MkdirAll(filepath.Dir(*outPub), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(*outPub, []byte(pub+"\n"), 0o644); err != nil {
			return err
		}
	}
	return writeJSON(map[string]any{
		"publicKey":      pub,
		"privateKeyPath": *outPriv,
		"publicKeyPath":  *outPub,
	})
}

func runSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	keyFlag := fs.String("key", "", "Ed25519 private key file path or raw Base64 (defaults to RELEASE_SIGNING_PRIVATE_KEY env)")
	filePath := fs.String("file", "", "Target file path to hash and sign")
	versionFlag := fs.String("version", "", "Release version bound into signature (e.g. 6)")
	kindFlag := fs.String("kind", "portable", "Release asset kind (portable | installer | delta)")
	fromFlag := fs.String("from", "", "Source version for delta assets")
	resultJSON := fs.String("result-json", "", "Optional path to write result JSON atomically")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*filePath) == "" {
		return errors.New("-file is required")
	}
	if strings.TrimSpace(*versionFlag) == "" {
		return errors.New("-version is required to bind release version into signature")
	}
	priv, err := loadPrivateKey(*keyFlag)
	if err != nil {
		return err
	}
	shaHex, sizeBytes, err := hashFile(*filePath)
	if err != nil {
		return err
	}
	sig, err := updater.SignReleaseAsset(priv, *versionFlag, *kindFlag, *fromFlag, shaHex)
	if err != nil {
		return err
	}
	return writeJSONResult(*resultJSON, map[string]any{
		"file":        *filePath,
		"version":     strings.TrimPrefix(strings.TrimSpace(*versionFlag), "v"),
		"kind":        updater.NormalizeAssetKind(*kindFlag),
		"fromVersion": strings.TrimPrefix(strings.TrimSpace(*fromFlag), "v"),
		"sha256":      shaHex,
		"sizeBytes":   sizeBytes,
		"signature":   sig,
	})
}

func runDiff(args []string) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fromVer := fs.String("from", "", "Source version (e.g. 4)")
	toVer := fs.String("to", "", "Target version (e.g. 5)")
	oldZip := fs.String("old-zip", "", "Source portable ZIP path")
	newZip := fs.String("new-zip", "", "Target portable ZIP path")
	outPath := fs.String("out", "", "Output .delta file path")
	keyFlag := fs.String("key", "", "Optional Ed25519 private key file path or Base64")
	resultJSON := fs.String("result-json", "", "Optional path to write result JSON atomically")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*fromVer) == "" || strings.TrimSpace(*toVer) == "" || strings.TrimSpace(*oldZip) == "" || strings.TrimSpace(*newZip) == "" || strings.TrimSpace(*outPath) == "" {
		return errors.New("-from, -to, -old-zip, -new-zip, and -out are all required")
	}

	tmpDir, err := os.MkdirTemp("", "agent_deck_gendelta_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	oldRoot, err := updater.PrepareStagedAppFromZip(*oldZip, filepath.Join(tmpDir, "old"))
	if err != nil {
		return fmt.Errorf("extract old zip: %w", err)
	}
	newRoot, err := updater.PrepareStagedAppFromZip(*newZip, filepath.Join(tmpDir, "new"))
	if err != nil {
		return fmt.Errorf("extract new zip: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		return err
	}
	tmpOut := *outPath + ".tmp"
	f, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	werr := updater.WriteDelta(f, *fromVer, *toVer, oldRoot, newRoot)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmpOut)
		return fmt.Errorf("generate delta: %w", werr)
	}
	_ = os.Remove(*outPath)
	if err := os.Rename(tmpOut, *outPath); err != nil {
		_ = os.Remove(tmpOut)
		return err
	}

	shaHex, sizeBytes, err := hashFile(*outPath)
	if err != nil {
		return err
	}
	sig := ""
	if strings.TrimSpace(*keyFlag) != "" || strings.TrimSpace(os.Getenv("RELEASE_SIGNING_PRIVATE_KEY")) != "" {
		priv, kerr := loadPrivateKey(*keyFlag)
		if kerr != nil {
			return kerr
		}
		sig, err = updater.SignReleaseAsset(priv, *toVer, "delta", *fromVer, shaHex)
		if err != nil {
			return err
		}
	}

	return writeJSONResult(*resultJSON, map[string]any{
		"fromVersion": strings.TrimPrefix(strings.TrimSpace(*fromVer), "v"),
		"toVersion":   strings.TrimPrefix(strings.TrimSpace(*toVer), "v"),
		"out":         *outPath,
		"sha256":      shaHex,
		"sizeBytes":   sizeBytes,
		"signature":   sig,
	})
}

func loadPrivateKey(flagVal string) (ed25519.PrivateKey, error) {
	raw := strings.TrimSpace(flagVal)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("RELEASE_SIGNING_PRIVATE_KEY"))
	}
	if raw == "" {
		return nil, errors.New("signing private key not provided (-key or RELEASE_SIGNING_PRIVATE_KEY)")
	}
	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		b, err := os.ReadFile(raw)
		if err != nil {
			return nil, err
		}
		raw = strings.TrimSpace(string(b))
	}
	return updater.ParsePrivateKey(raw)
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func writeJSON(v any) error {
	return writeJSONResult("", v)
}

func writeJSONResult(outFile string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if p := strings.TrimSpace(outFile); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
			return err
		}
		_ = os.Remove(p)
		if err := os.Rename(tmp, p); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	_, err = fmt.Println(string(raw))
	return err
}
