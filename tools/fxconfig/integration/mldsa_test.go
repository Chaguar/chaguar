/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package integration_test

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Chaguar/chaguar/tools/fxconfig/internal/cli/v1/cliio"
)

// TestMLDSAEndorsement checks that the committer commits namespace transactions endorsed by ML-DSA identities, both a
// regular user and the org Admin, and rejects one whose ML-DSA signature was tampered with.
func TestMLDSAEndorsement(t *testing.T) {
	t.Parallel()

	endpoints := setupMLDSAAdmin(t)

	testdata, err := filepath.Abs(filepath.Join(".", "testdata"))
	require.NoError(t, err)

	// org4Config returns the --config flag for an Org4 user, after checking that the user's cert is ML-DSA, so the
	// test can't pass with an ECDSA identity.
	org4Config := func(t *testing.T, user string) string {
		t.Helper()
		mspPath := filepath.Join(testdata, "crypto", "peerOrganizations", "org4.com", "users", user, "msp")
		certPEM, readErr := os.ReadFile(filepath.Join(mspPath, "signcerts", user+"-cert.pem"))
		require.NoError(t, readErr)
		block, _ := pem.Decode(certPEM)
		require.NotNil(t, block)
		cert, parseErr := x509.ParseCertificate(block.Bytes)
		require.NoError(t, parseErr)
		require.Equal(t, x509.MLDSA, cert.PublicKeyAlgorithm, user)
		return "--config=" + generateFxConfigFile(t, "Org4MSP", mspPath, endpoints)
	}
	configArg := org4Config(t, "endorser@org4.com")
	adminConfigArg := org4Config(t, "Admin@org4.com")

	policy := "--policy=AND('Org4MSP.member')"

	// createAndEndorse creates namespace ns, endorses it with the given config and returns the path of the endorsed
	// tx file.
	createAndEndorse := func(t *testing.T, ns, config string) string {
		t.Helper()
		tmpDir := t.TempDir()
		txFile := filepath.Join(tmpDir, "tx.json")
		endorsed := filepath.Join(tmpDir, "tx_endorsed.json")

		_, cmdErr := fxconfig(t, "namespace", "create", ns, config, policy, "--output="+txFile)
		require.NoError(t, cmdErr)

		_, cmdErr = fxconfig(t, "tx", "endorse", txFile, config, "--output="+endorsed)
		require.NoError(t, cmdErr)
		return endorsed
	}

	// the committer must reject a tampered ML-DSA signature
	data, err := os.ReadFile(createAndEndorse(t, "mldsa_ns_tampered", configArg))
	require.NoError(t, err)
	codec := &cliio.JSONCodec{}
	id, tx, err := codec.Decode(data)
	require.NoError(t, err)
	// the decode/encode round trip must not change the tx, so only the flipped byte can make it invalid
	roundTrip, err := codec.Encode(id, tx)
	require.NoError(t, err)
	require.JSONEq(t, string(data), string(roundTrip))
	require.Len(t, tx.Endorsements, 1)
	require.Len(t, tx.Endorsements[0].EndorsementsWithIdentity, 1)
	sig := tx.Endorsements[0].EndorsementsWithIdentity[0].Endorsement
	require.Len(t, sig, 3309) // ML-DSA-65 signature size
	sig[0] ^= 0xff            // sig[0] is in the challenge hash, so the signature still decodes but no longer verifies
	data, err = codec.Encode(id, tx)
	require.NoError(t, err)
	tampered := filepath.Join(t.TempDir(), "tx_tampered.json")
	require.NoError(t, os.WriteFile(tampered, data, 0o600)) //nolint:gosec // test temp file

	_, err = fxconfig(t, "tx", "submit", "--wait", tampered, configArg)
	require.EqualError(t, err, "transaction failed with status: ABORTED_SIGNATURE_INVALID")

	// valid ML-DSA endorsements by a user and by the Admin commit
	for ns, config := range map[string]string{"mldsa_ns": configArg, "mldsa_ns_admin": adminConfigArg} {
		stdOut, submitErr := fxconfig(t, "tx", "submit", "--wait", createAndEndorse(t, ns, config), config)
		require.NoError(t, submitErr, ns)
		require.Contains(t, stdOut, "Transaction status: COMMITTED", "%s stdout: %s", ns, stdOut)
	}

	assert.EventuallyWithT(t, func(ct *assert.CollectT) {
		stdOut, listErr := fxconfig(t, "namespace", "list", configArg)
		require.NoError(ct, listErr)
		nss, parseErr := parseNamespaceList(stdOut)
		require.NoError(ct, parseErr)
		require.Contains(ct, nss, Namespace{Name: "mldsa_ns", Version: 0})
		require.Contains(ct, nss, Namespace{Name: "mldsa_ns_admin", Version: 0})
		require.NotContains(ct, nss, Namespace{Name: "mldsa_ns_tampered", Version: 0})
	}, eventuallyTimeout, eventuallyTick)
}
