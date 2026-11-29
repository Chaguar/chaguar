/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package app

import (
	"context"

	"github.com/Chaguar/common/api/applicationpb"

	"github.com/hyperledger/fabric-x/tools/fxconfig/internal/transaction"
)

// MergeTransactions combines multiple transactions into a single transaction.
// Useful for collecting endorsements from multiple organizations.
func (*AdminApp) MergeTransactions(_ context.Context, txs []*applicationpb.Tx) (*applicationpb.Tx, error) {
	return transaction.Merge(txs)
}
