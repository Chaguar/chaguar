/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hyperledger/fabric-lib-go/bccsp/sw"
	cb "github.com/hyperledger/fabric-protos-go-apiv2/common"
	ab "github.com/hyperledger/fabric-protos-go-apiv2/orderer"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/Chaguar/committer/utils/signature"
	"github.com/Chaguar/common/api/applicationpb"
	"github.com/Chaguar/common/api/committerpb"
	"github.com/Chaguar/common/api/msppb"
	"github.com/Chaguar/common/common/policydsl"
	"github.com/Chaguar/common/msp"
	"github.com/Chaguar/common/protoutil"
	"github.com/Chaguar/common/tools/cryptogen"
	"github.com/Chaguar/common/tools/pkg/comm"

	cli "github.com/Chaguar/chaguar/tools/fxconfig/internal/cli/v1"
)

// These tests run the real CLI over mTLS, with ECDSA and ML-DSA keys, against fake orderer and query servers.
// They check the submitted envelope the way the orderer and committer would, using the committer's own namespace
// verifier. The integration tests can't cover this because their committer container runs without TLS.

const flowPolicy = "AND('Org1MSP.member', 'Org2MSP.member')"

var flowOrgs = []string{"Org1", "Org2"}

// fakeQuery answers the config version lookup of namespace create.
type fakeQuery struct {
	committerpb.UnimplementedQueryServiceServer
}

func (fakeQuery) GetConfigTransaction(context.Context, *emptypb.Empty) (*applicationpb.ConfigTransaction, error) {
	return &applicationpb.ConfigTransaction{Version: 1}, nil
}

// fakeOrderer records every broadcast envelope and acknowledges it.
type fakeOrderer struct {
	ab.UnimplementedAtomicBroadcastServer

	mu   sync.Mutex
	envs []*cb.Envelope
}

func (o *fakeOrderer) Broadcast(stream grpc.BidiStreamingServer[cb.Envelope, ab.BroadcastResponse]) error {
	env, err := stream.Recv()
	if err != nil {
		return err
	}
	o.mu.Lock()
	o.envs = append(o.envs, env)
	o.mu.Unlock()
	return stream.Send(&ab.BroadcastResponse{Status: cb.Status_SUCCESS})
}

func (o *fakeOrderer) envelopes() []*cb.Envelope {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.envs
}

func TestNamespaceFlow(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		alg     string
		wantAlg x509.PublicKeyAlgorithm
	}{
		{alg: cryptogen.ECDSA, wantAlg: x509.ECDSA},
		{alg: cryptogen.MLDSA65, wantAlg: x509.MLDSA},
	} {
		t.Run(tt.alg, func(t *testing.T) {
			t.Parallel()

			crypto := generateFlowCrypto(t, tt.alg)
			org1, org2 := orgDir(crypto, "Org1"), orgDir(crypto, "Org2")
			serverTLS := filepath.Join(org1, "peers", "peer0", "tls")

			// make sure cryptogen honored alg for both the MSP signer and TLS
			requireCertAlg(t, filepath.Join(userDir(org1, "Org1"), "msp", "signcerts", "endorser@org1.com-cert.pem"),
				tt.wantAlg)
			requireCertAlg(t, filepath.Join(serverTLS, "server.crt"), tt.wantAlg)
			requireCertAlg(t, filepath.Join(userDir(org2, "Org2"), "tls", "client.crt"), tt.wantAlg)

			orderer := &fakeOrderer{}
			addr := startFlowServer(t, serverTLS, orderer, []string{
				filepath.Join(userDir(org1, "Org1"), "tls", "ca.crt"),
				filepath.Join(userDir(org2, "Org2"), "tls", "ca.crt"),
			})

			cfg1 := writeFlowConfig(t, crypto, "Org1", addr)
			cfg2 := writeFlowConfig(t, crypto, "Org2", addr)

			dir := t.TempDir()
			tx, tx1, tx2, merged := filepath.Join(dir, "tx.json"), filepath.Join(dir, "tx1.json"),
				filepath.Join(dir, "tx2.json"), filepath.Join(dir, "merged.json")
			runCLI(t, "namespace", "create", "ns1", "--config="+cfg1, "--policy="+flowPolicy, "--output="+tx)
			runCLI(t, "tx", "endorse", tx, "--config="+cfg1, "--output="+tx1)
			runCLI(t, "tx", "endorse", tx, "--config="+cfg2, "--output="+tx2)
			runCLI(t, "tx", "merge", tx1, tx2, "--output="+merged)
			runCLI(t, "tx", "submit", merged, "--config="+cfg1)

			envs := orderer.envelopes()
			require.Len(t, envs, 1)
			verifyLikeCommitter(t, envs[0], newChannelMSPManager(t, org1, org2))
		})
	}
}

// verifyLikeCommitter checks what the orderer and committer check: the envelope signature by its creator, the txID
// binding, and every namespace's endorsements against the policy, with the committer's own verifier.
func verifyLikeCommitter(t *testing.T, env *cb.Envelope, mgr msp.MSPManager) {
	t.Helper()

	payload := &cb.Payload{}
	require.NoError(t, proto.Unmarshal(env.GetPayload(), payload))
	chdr, err := protoutil.UnmarshalChannelHeader(payload.GetHeader().GetChannelHeader())
	require.NoError(t, err)
	shdr, err := protoutil.UnmarshalSignatureHeader(payload.GetHeader().GetSignatureHeader())
	require.NoError(t, err)

	creatorID := &msppb.Identity{}
	require.NoError(t, proto.Unmarshal(shdr.GetCreator(), creatorID))
	creator, err := mgr.DeserializeIdentity(creatorID)
	require.NoError(t, err)
	require.NoError(t, creator.Verify(env.GetPayload(), env.GetSignature()))
	require.Equal(t, protoutil.ComputeTxID(shdr.GetNonce(), shdr.GetCreator()), chdr.GetTxId())

	tx := &applicationpb.Tx{}
	require.NoError(t, proto.Unmarshal(payload.GetData(), tx))
	require.NotEmpty(t, tx.GetNamespaces())

	rule, err := policydsl.FromString(flowPolicy)
	require.NoError(t, err)
	v, err := signature.NewNsVerifierFromMsp(protoutil.MarshalOrPanic(rule), mgr)
	require.NoError(t, err)
	for i := range tx.GetNamespaces() {
		require.NoError(t, v.VerifyNs(chdr.GetTxId(), tx, i))
	}

	// without Org2's endorsement the AND policy must fail, so the check above isn't vacuous
	partial := proto.CloneOf(tx)
	eids := partial.GetEndorsements()[0].GetEndorsementsWithIdentity()
	require.Len(t, eids, 2)
	partial.Endorsements[0].EndorsementsWithIdentity = eids[:1]
	require.Error(t, v.VerifyNs(chdr.GetTxId(), partial, 0))
}

// newChannelMSPManager sets up verifying MSPs for the orgs like a V3 channel does.
func newChannelMSPManager(t *testing.T, orgDirs ...string) msp.MSPManager {
	t.Helper()

	cp, err := sw.NewDefaultSecurityLevelWithKeystore(sw.NewDummyKeyStore())
	require.NoError(t, err)

	msps := make([]msp.MSP, 0, len(orgDirs))
	for i, dir := range orgDirs {
		conf, err := msp.GetVerifyingMspConfig(filepath.Join(dir, "msp"), flowOrgs[i]+"MSP", "bccsp")
		require.NoError(t, err)
		m, err := msp.New(&msp.BCCSPNewOpts{NewBaseOpts: msp.NewBaseOpts{Version: msp.MSPv3_0}}, cp)
		require.NoError(t, err)
		require.NoError(t, m.Setup(conf))
		msps = append(msps, m)
	}

	mgr := msp.NewMSPManager()
	require.NoError(t, mgr.Setup(msps))
	return mgr
}

// generateFlowCrypto generates Org1 (with a TLS server node for localhost) and Org2, each with an endorser user.
func generateFlowCrypto(t *testing.T, alg string) string {
	t.Helper()

	dir := t.TempDir()
	cfg := &cryptogen.Config{}
	for i, org := range flowOrgs {
		spec := cryptogen.OrgSpec{
			Name:   org,
			Domain: strings.ToLower(org) + ".com",
			CA:     cryptogen.NodeSpec{PublicKeyAlgorithm: alg},
			Users: cryptogen.UsersSpec{
				PublicKeyAlgorithm: alg,
				Specs:              []cryptogen.UserSpec{{Name: "endorser"}},
			},
		}
		if i == 0 {
			spec.Template = cryptogen.NodeTemplate{Count: 1, SANS: []string{"localhost"}, PublicKeyAlgorithm: alg}
		}
		cfg.PeerOrgs = append(cfg.PeerOrgs, spec)
	}
	require.NoError(t, cryptogen.Generate(dir, cfg))
	return dir
}

func orgDir(crypto, org string) string {
	return filepath.Join(crypto, "peerOrganizations", strings.ToLower(org)+".com")
}

func userDir(orgDir, org string) string {
	return filepath.Join(orgDir, "users", "endorser@"+strings.ToLower(org)+".com")
}

func requireCertAlg(t *testing.T, path string, want x509.PublicKeyAlgorithm) {
	t.Helper()

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	block, _ := pem.Decode(raw)
	require.NotNil(t, block, path)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	require.Equal(t, want, cert.PublicKeyAlgorithm, path)
}

// startFlowServer serves the fake orderer and query service over mTLS and returns its address.
func startFlowServer(t *testing.T, tlsDir string, orderer *fakeOrderer, clientCAs []string) string {
	t.Helper()

	cert, err := os.ReadFile(filepath.Join(tlsDir, "server.crt"))
	require.NoError(t, err)
	key, err := os.ReadFile(filepath.Join(tlsDir, "server.key"))
	require.NoError(t, err)
	roots := make([][]byte, 0, len(clientCAs))
	for _, p := range clientCAs {
		ca, readErr := os.ReadFile(p)
		require.NoError(t, readErr)
		roots = append(roots, ca)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv, err := comm.NewGRPCServerFromListener(lis, comm.ServerConfig{SecOpts: comm.SecureOptions{
		UseTLS:            true,
		Certificate:       cert,
		Key:               key,
		RequireClientCert: true,
		ClientRootCAs:     roots,
	}})
	require.NoError(t, err)
	ab.RegisterAtomicBroadcastServer(srv.Server(), orderer)
	committerpb.RegisterQueryServiceServer(srv.Server(), fakeQuery{})
	go func() { _ = srv.Start() }()
	t.Cleanup(srv.Stop)

	return lis.Addr().String()
}

// writeFlowConfig writes an fxconfig config for the org's endorser that talks to addr over mTLS.
func writeFlowConfig(t *testing.T, crypto, org, addr string) string {
	t.Helper()

	user := userDir(orgDir(crypto, org), org)
	serverCA := filepath.Join(orgDir(crypto, "Org1"), "peers", "peer0", "tls", "ca.crt")
	content := fmt.Sprintf(`
msp:
  localMspID: %[1]sMSP
  configPath: %[2]s/msp
tls:
  enabled: true
  rootCerts: [%[3]s]
  clientKey: %[2]s/tls/client.key
  clientCert: %[2]s/tls/client.crt
  serverNameOverride: localhost
orderer:
  address: %[4]s
  channel: mychannel
  connectionTimeout: 10s
queries:
  address: %[4]s
  connectionTimeout: 10s
`, org, user, serverCA, addr)
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// runCLI runs fxconfig in-process with the production wiring.
func runCLI(t *testing.T, args ...string) {
	t.Helper()

	var out bytes.Buffer
	cmd := cli.NewRootCommand(&cli.CLIContext{}, newApp)
	cmd.SetContext(t.Context())
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	require.NoError(t, cmd.Execute(), "fxconfig %v: %s", args, out.String())
}
