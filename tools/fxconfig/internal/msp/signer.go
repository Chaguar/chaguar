/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package msp provides MSP (Membership Service Provider) signing identity management.
package msp

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"path"

	"github.com/hyperledger/fabric-lib-go/bccsp/sw"
	mspproto "github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"

	"github.com/Chaguar/common/api/msppb"
	"github.com/Chaguar/common/msp"

	"github.com/Chaguar/chaguar/tools/fxconfig/internal/config"
)

// GetSignerIdentityFromMSP returns the default signing identity from MSP configuration.
//
//nolint:ireturn
func GetSignerIdentityFromMSP(cfg config.MSPConfig) (msp.SigningIdentity, error) {
	thisMSP, err := setupMSP(cfg)
	if err != nil {
		return nil, fmt.Errorf("msp setup error: %w", err)
	}

	sid, err := thisMSP.GetDefaultSigningIdentity()
	if err != nil {
		return nil, fmt.Errorf("get signer identity error: %w", err)
	}

	return sid, nil
}

// setupMSP creates an MSP instance with file-based BCCSP keystore from the given configuration.
//
//nolint:ireturn
func setupMSP(mspCfg config.MSPConfig) (msp.MSP, error) {
	conf, err := msp.GetLocalMspConfig(mspCfg.ConfigPath, nil, mspCfg.LocalMspID)
	if err != nil {
		return nil, fmt.Errorf("error getting local msp config from %v: %w", mspCfg.ConfigPath, err)
	}

	// TODO: get proper BCCSP connfiguration via config

	dir := path.Join(mspCfg.ConfigPath, "keystore")
	ks, err := sw.NewFileBasedKeyStore(nil, dir, true)
	if err != nil {
		return nil, err
	}

	cp, err := sw.NewDefaultSecurityLevelWithKeystore(ks)
	if err != nil {
		return nil, err
	}

	thisMSP, err := msp.New(&msp.BCCSPNewOpts{NewBaseOpts: msp.NewBaseOpts{Version: mspVersion(conf)}}, cp)
	if err != nil {
		return nil, err
	}

	err = thisMSP.Setup(conf)
	if err != nil {
		return nil, err
	}

	return thisMSP, nil
}

// mspVersion returns MSPv3_0 if an admin certificate is not ECDSA (e.g. ML-DSA or Ed25519) and MSPv1_0 otherwise.
// MSPv1_0 validates only the admin certs and accepts only ECDSA. MSPv3_0 accepts the others, but also rejects MSPs
// without admincerts or an admin NodeOU (e.g. plain fabric-ca-client enroll output), which MSPv1_0 loads.
// Errors are left to Setup, which reports them with context.
func mspVersion(conf *mspproto.MSPConfig) msp.MSPVersion {
	var fabricConf msppb.FabricMSPConfig
	if proto.Unmarshal(conf.GetConfig(), &fabricConf) != nil {
		return msp.MSPv1_0
	}
	for _, admin := range fabricConf.GetAdmins() {
		block, _ := pem.Decode(admin)
		if block == nil {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err == nil && cert.PublicKeyAlgorithm != x509.ECDSA {
			return msp.MSPv3_0
		}
	}
	return msp.MSPv1_0
}
