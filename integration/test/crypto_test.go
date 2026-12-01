// Copyright IBM Corp. All Rights Reserved.
//
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"crypto/mldsa"
	"crypto/x509"
	"encoding/pem"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Chaguar/common/tools/cryptogen"
)

func TestCryptoFixtureUsesMLDSA65(t *testing.T) {
	data, err := os.ReadFile("networkconfig/crypto-config.yaml")
	require.NoError(t, err)
	config, err := cryptogen.ParseConfig(string(data))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, cryptogen.Generate(dir, config))

	seen := make(map[string]bool)
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() || (filepath.Ext(name) != ".pem" && filepath.Ext(name) != ".crt") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		block, _ := pem.Decode(body)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil // Key and non-certificate files are not certificates.
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return err
		}
		pub, ok := cert.PublicKey.(*mldsa.PublicKey)
		if !ok || pub.Parameters() != mldsa.MLDSA65() || cert.SignatureAlgorithm != x509.MLDSA65 {
			t.Fatalf("%s: expected ML-DSA-65 key and signature, got %T and %v", path, cert.PublicKey, cert.SignatureAlgorithm)
		}
		seen[cert.Subject.CommonName] = true
		return nil
	})
	require.NoError(t, err)
	for _, name := range []string{"consenter.orderer-org-1", "loadgen.peer-org-0", "client@peer-org-1", "Admin@orderer-org-1", "tlsca.peer-org-0", "committer-db.peer-org-0", "explorer-db.peer-org-0"} {
		require.True(t, seen[name], "missing certificate for %s", name)
	}
}
