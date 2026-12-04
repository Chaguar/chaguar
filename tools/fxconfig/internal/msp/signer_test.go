/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package msp

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/hyperledger/fabric-lib-go/bccsp/factory"
	"github.com/stretchr/testify/require"

	"github.com/Chaguar/common/tools/cryptogen"

	"github.com/Chaguar/chaguar/tools/fxconfig/internal/config"
)

// TestMain initializes the process-wide BCCSP factory, which msp.GetLocalMspConfig sets up only once, from its
// first caller's keystore dir. Without it, a parallel subtest with an invalid path can win and fail all others.
func TestMain(m *testing.M) {
	if err := factory.InitFactories(nil); err != nil {
		panic(err)
	}
	m.Run()
}

// testdataMSPDir returns the path to the local MSP testdata directory.
// Go sets the working directory to the package directory during tests.
func testdataMSPDir() string {
	return "testdata/msp"
}

func TestGetSignerIdentityFromMSP(t *testing.T) {
	t.Parallel()

	t.Run("success with valid MSP directory", func(t *testing.T) {
		t.Parallel()

		cfg := config.MSPConfig{
			LocalMspID: "Org1MSP",
			ConfigPath: testdataMSPDir(),
		}

		sid, err := GetSignerIdentityFromMSP(cfg)

		require.NoError(t, err)
		require.NotNil(t, sid)
		require.Equal(t, "Org1MSP", sid.GetMSPIdentifier())
	})

	t.Run("error with empty config path", func(t *testing.T) {
		t.Parallel()

		cfg := config.MSPConfig{
			LocalMspID: "Org1MSP",
			ConfigPath: "",
		}

		_, err := GetSignerIdentityFromMSP(cfg)

		require.Error(t, err)
		require.Contains(t, err.Error(), "msp setup error")
	})

	t.Run("error with non-existent config path", func(t *testing.T) {
		t.Parallel()

		cfg := config.MSPConfig{
			LocalMspID: "Org1MSP",
			ConfigPath: "/does/not/exist",
		}

		_, err := GetSignerIdentityFromMSP(cfg)

		require.Error(t, err)
		require.Contains(t, err.Error(), "msp setup error")
	})

	t.Run("signer can sign data", func(t *testing.T) {
		t.Parallel()

		cfg := config.MSPConfig{
			LocalMspID: "Org1MSP",
			ConfigPath: testdataMSPDir(),
		}

		sid, err := GetSignerIdentityFromMSP(cfg)
		require.NoError(t, err)

		sig, err := sid.Sign([]byte("test message"))
		require.NoError(t, err)
		require.NotEmpty(t, sig)
	})

	// Guards that ECDSA MSPs keep using MSPv1_0: MSPv3_0 rejects an MSP without admincerts or an admin NodeOU,
	// e.g. plain fabric-ca-client enroll output.
	t.Run("success without admincerts", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.CopyFS(dir, os.DirFS(testdataMSPDir())))
		require.NoError(t, os.RemoveAll(filepath.Join(dir, "admincerts")))

		sid, err := GetSignerIdentityFromMSP(config.MSPConfig{LocalMspID: "Org1MSP", ConfigPath: dir})

		require.NoError(t, err)
		require.Equal(t, "Org1MSP", sid.GetMSPIdentifier())
	})

	t.Run("signer can serialize identity", func(t *testing.T) {
		t.Parallel()

		cfg := config.MSPConfig{
			LocalMspID: "Org1MSP",
			ConfigPath: testdataMSPDir(),
		}

		sid, err := GetSignerIdentityFromMSP(cfg)
		require.NoError(t, err)

		serialized, err := sid.Serialize()
		require.NoError(t, err)
		require.NotEmpty(t, serialized)
	})
}

// TestGetSignerIdentityFromGeneratedMSP loads cryptogen output for each key type and admin layout.
// Ed25519 and ML-DSA admincerts need MSPv3_0, since MSPv1_0 accepts only ECDSA.
func TestGetSignerIdentityFromGeneratedMSP(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		alg      string
		wantAlg  x509.PublicKeyAlgorithm
		nodeOUs  bool
		noAdmins bool
	}{
		{name: "ecdsa", alg: cryptogen.ECDSA, wantAlg: x509.ECDSA},
		{name: "ed25519", alg: cryptogen.ED25519, wantAlg: x509.Ed25519},
		{name: "mldsa65", alg: cryptogen.MLDSA65, wantAlg: x509.MLDSA},
		{name: "mldsa65 with NodeOUs", alg: cryptogen.MLDSA65, wantAlg: x509.MLDSA, nodeOUs: true},
		{name: "mldsa65 without admincerts", alg: cryptogen.MLDSA65, wantAlg: x509.MLDSA, noAdmins: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, cryptogen.Generate(dir, &cryptogen.Config{PeerOrgs: []cryptogen.OrgSpec{{
				Name:          "Org1",
				Domain:        "org1.com",
				EnableNodeOUs: tt.nodeOUs,
				CA:            cryptogen.NodeSpec{PublicKeyAlgorithm: tt.alg},
				Users: cryptogen.UsersSpec{
					PublicKeyAlgorithm: tt.alg,
					Specs:              []cryptogen.UserSpec{{Name: "endorser"}},
				},
			}}}))
			mspDir := filepath.Join(dir, "peerOrganizations", "org1.com", "users", "endorser@org1.com", "msp")
			if tt.nodeOUs {
				require.FileExists(t, filepath.Join(mspDir, "config.yaml"))
			} else {
				require.DirExists(t, filepath.Join(mspDir, "admincerts"))
			}
			if tt.noAdmins {
				require.NoError(t, os.RemoveAll(filepath.Join(mspDir, "admincerts")))
			}

			sid, err := GetSignerIdentityFromMSP(config.MSPConfig{LocalMspID: "Org1MSP", ConfigPath: mspDir})
			require.NoError(t, err)

			// make sure cryptogen honored alg, so the test exercises the key type it claims to
			certPEM, err := sid.GetCertificatePEM()
			require.NoError(t, err)
			block, _ := pem.Decode(certPEM)
			require.NotNil(t, block)
			cert, err := x509.ParseCertificate(block.Bytes)
			require.NoError(t, err)
			require.Equal(t, tt.wantAlg, cert.PublicKeyAlgorithm)

			msg := []byte("test message")
			sig, err := sid.Sign(msg)
			require.NoError(t, err)
			require.NoError(t, sid.Verify(msg, sig))
		})
	}
}
