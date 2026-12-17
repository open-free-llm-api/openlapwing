//go:build ignore

// Helper CLI to generate an Ed25519 release signing keypair or sign checksums.sha256.
//
// Usage:
//   go run ./scripts/sign_checksums.go keygen
//   LAPWING_UPDATE_SIGNING_KEY=<base64-seed-or-privkey> go run ./scripts/sign_checksums.go sign \
//     --version 0.2.0 --in dist/release/checksums.sha256 --out dist/release/checksums.sha256.sig
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: sign_checksums.go <keygen|sign>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "keygen":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fmt.Fprintf(os.Stderr, "keygen failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("LAPWING_UPDATE_SIGNING_KEY (GitHub Secret, keep private):\n%s\n\n", base64.StdEncoding.EncodeToString(priv.Seed()))
		fmt.Printf("LAPWING_UPDATE_SIGNING_PUBKEY (GitHub Variable, public):\n%s\n", base64.StdEncoding.EncodeToString(pub))
	case "sign":
		fs := flag.NewFlagSet("sign", flag.ExitOnError)
		ver := fs.String("version", "", "Release version (e.g. 0.2.0)")
		inPath := fs.String("in", "dist/release/checksums.sha256", "Input checksums file")
		outPath := fs.String("out", "dist/release/checksums.sha256.sig", "Output signature file")
		_ = fs.Parse(os.Args[2:])

		rawKey := strings.TrimSpace(os.Getenv("LAPWING_UPDATE_SIGNING_KEY"))
		if rawKey == "" {
			fmt.Fprintln(os.Stderr, "LAPWING_UPDATE_SIGNING_KEY env var is required")
			os.Exit(1)
		}
		keyBytes, err := base64.StdEncoding.DecodeString(rawKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid base64 signing key: %v\n", err)
			os.Exit(1)
		}
		var priv ed25519.PrivateKey
		switch len(keyBytes) {
		case ed25519.SeedSize:
			priv = ed25519.NewKeyFromSeed(keyBytes)
		case ed25519.PrivateKeySize:
			priv = ed25519.PrivateKey(keyBytes)
		default:
			fmt.Fprintf(os.Stderr, "unexpected signing key length %d (want 32-byte seed or 64-byte private key)\n", len(keyBytes))
			os.Exit(1)
		}
		v := strings.TrimPrefix(strings.TrimSpace(*ver), "v")
		if v == "" {
			fmt.Fprintln(os.Stderr, "--version is required")
			os.Exit(1)
		}
		checksumsBytes, err := os.ReadFile(*inPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", *inPath, err)
			os.Exit(1)
		}
		payload := []byte("openlapwing-release:" + v + "\n" + string(checksumsBytes))
		sig := ed25519.Sign(priv, payload)
		sigB64 := base64.StdEncoding.EncodeToString(sig) + "\n"
		if err := os.WriteFile(*outPath, []byte(sigB64), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", *outPath, err)
			os.Exit(1)
		}
		fmt.Printf("Signed %s -> %s (v%s)\n", *inPath, *outPath, v)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
}
