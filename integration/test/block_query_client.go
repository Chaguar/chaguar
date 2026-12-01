/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/
package test

import (
	"context"
	"testing"
	"time"

	common "github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-x-common/api/committerpb"
	"github.com/hyperledger/fabric-x-common/tools/pkg/comm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

type BlockQueryClient struct {
	Endpoint   string
	TLSCACerts [][]byte
	Key        []byte
	Cert       []byte
}

func NewBlockQueryClient(t *testing.T, endpoint string, key []byte, cert []byte, caCerts [][]byte) *BlockQueryClient {
	t.Helper()

	return &BlockQueryClient{
		Endpoint:   endpoint,
		TLSCACerts: caCerts,
		Key:        key,
		Cert:       cert,
	}
}

// PullBlocks returns the committer's blocks 0 to height-1, where height is the committer's
// blockchain height when PullBlocks is called.
func (c *BlockQueryClient) PullBlocks(t *testing.T, ctx context.Context) []*common.Block {
	t.Helper()

	client, conn := c.createClient(t)
	defer conn.Close()

	info, err := (*client).GetBlockchainInfo(ctx, &emptypb.Empty{})
	require.NoError(t, err, "failed to get blockchain info")

	bcHeight := info.GetHeight()
	t.Logf("Blockchain height: %d", bcHeight)

	blocks := make([]*common.Block, 0, bcHeight)
	for targetBlockNum := range bcHeight {
		block, err := (*client).GetBlockByNumber(ctx, &committerpb.BlockNumber{Number: targetBlockNum})
		require.NoError(t, err, "failed to get block %d", targetBlockNum)

		t.Logf("Retrieved Block Header: Number=%d, DataHash=%x\n",
			block.GetHeader().GetNumber(),
			block.GetHeader().GetDataHash(),
		)
		blocks = append(blocks, block)
	}
	return blocks
}

// WaitForHeight waits until the committer's blockchain height reaches height, that is,
// until the committer has committed blocks 0 to height-1.
func (c *BlockQueryClient) WaitForHeight(t *testing.T, ctx context.Context, height uint64) {
	t.Helper()

	client, conn := c.createClient(t)
	defer conn.Close()

	timeout := time.Minute
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		// Each poll gets its own timeout, so a stalled call fails this tick and the next tick retries.
		callCtx, callCancel := context.WithTimeout(ctx, 5*time.Second)
		defer callCancel()
		info, err := (*client).GetBlockchainInfo(callCtx, &emptypb.Empty{})
		require.NoError(ct, err, "failed to get blockchain info")
		require.GreaterOrEqual(ct, info.GetHeight(), height, "the committer has not committed all the blocks yet")
	}, timeout, 100*time.Millisecond)
	t.Logf("Blockchain height reached: %d", height)
}

func (c *BlockQueryClient) createClient(t *testing.T) (*committerpb.SidecarServiceClient, *grpc.ClientConn) {
	t.Helper()

	serverRootCAs := append([][]byte{}, c.TLSCACerts...)

	// create a gRPC connection to the assembler
	grpcClient := comm.ClientConfig{
		KaOpts: comm.KeepaliveOptions{
			ClientInterval: time.Hour,
			ClientTimeout:  time.Hour,
		},
		SecOpts: comm.SecureOptions{
			Key:               c.Key,
			Certificate:       c.Cert,
			RequireClientCert: true,
			UseTLS:            true,
			ServerRootCAs:     serverRootCAs,
		},
		DialTimeout: time.Second * 5,
	}

	conn, err := grpcClient.Dial(c.Endpoint)
	require.NoError(t, err, "failed to dial gRPC server")

	blockClient := committerpb.NewSidecarServiceClient(conn)

	return &blockClient, conn
}
