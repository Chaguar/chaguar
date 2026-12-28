/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }

func TestTLSConfig_IsEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		cfg      *TLSConfig
		expected bool
	}{
		{"nil receiver", (*TLSConfig)(nil), false},
		{"nil Enabled pointer", &TLSConfig{}, false},
		{"Enabled false", &TLSConfig{Enabled: boolPtr(false)}, false},
		{"Enabled true", &TLSConfig{Enabled: boolPtr(true)}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.expected, tc.cfg.IsEnabled())
		})
	}
}

func TestTLSConfig_Normalize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		cfg      *TLSConfig
		wantBool bool
	}{
		{"nil Enabled", &TLSConfig{}, false},
		{"already false", &TLSConfig{Enabled: boolPtr(false)}, false},
		{"already true", &TLSConfig{Enabled: boolPtr(true)}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.cfg.Normalize()
			require.NotNil(t, tc.cfg.Enabled)
			require.Equal(t, tc.wantBool, *tc.cfg.Enabled)
		})
	}
}

func TestTLSConfig_InheritFrom(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		child  *TLSConfig
		parent *TLSConfig
		check  func(t *testing.T, result *TLSConfig)
	}{
		{
			name:   "nil parent returns child as-is",
			child:  &TLSConfig{Enabled: boolPtr(true), ClientKeyPath: "key.pem"},
			parent: nil,
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.True(t, *result.Enabled)
				require.Equal(t, "key.pem", result.ClientKeyPath)
			},
		},
		{
			name:  "nil child inherits all parent fields",
			child: nil,
			parent: &TLSConfig{
				Enabled: boolPtr(true), ClientKeyPath: "parent-key.pem", ClientCertPath: "parent-cert.pem",
			},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.True(t, *result.Enabled)
				require.Equal(t, "parent-key.pem", result.ClientKeyPath)
				require.Equal(t, "parent-cert.pem", result.ClientCertPath)
			},
		},
		{
			name:  "child fields win over parent",
			child: &TLSConfig{Enabled: boolPtr(false), ClientKeyPath: "child-key.pem"},
			parent: &TLSConfig{
				Enabled: boolPtr(true), ClientKeyPath: "parent-key.pem", ClientCertPath: "parent-cert.pem",
			},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.False(t, *result.Enabled)
				require.Equal(t, "child-key.pem", result.ClientKeyPath)
				require.Equal(t, "parent-cert.pem", result.ClientCertPath)
			},
		},
		{
			name:  "empty child inherits all parent fields",
			child: &TLSConfig{},
			parent: &TLSConfig{
				Enabled: boolPtr(true), ClientKeyPath: "p-key.pem", ServerNameOverride: "override",
			},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.True(t, *result.Enabled)
				require.Equal(t, "p-key.pem", result.ClientKeyPath)
				require.Equal(t, "override", result.ServerNameOverride)
			},
		},
		{
			name:   "child RootCertPaths appends to parent",
			child:  &TLSConfig{RootCertPaths: []string{"child-ca.pem"}},
			parent: &TLSConfig{RootCertPaths: []string{"parent-ca.pem"}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Equal(t, []string{"parent-ca.pem", "child-ca.pem"}, result.RootCertPaths)
			},
		},
		{
			name:   "empty child RootCertPaths falls back to parent",
			child:  &TLSConfig{},
			parent: &TLSConfig{RootCertPaths: []string{"parent-ca.pem"}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Equal(t, []string{"parent-ca.pem"}, result.RootCertPaths)
			},
		},
		{
			name:   "child RootCertPaths appends to parent (shared CA + service-specific CA)",
			child:  &TLSConfig{RootCertPaths: []string{"service-ca.pem"}},
			parent: &TLSConfig{RootCertPaths: []string{"shared-ca1.pem", "shared-ca2.pem"}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Equal(t, []string{"shared-ca1.pem", "shared-ca2.pem", "service-ca.pem"}, result.RootCertPaths)
			},
		},
		{
			name:   "both parent and child RootCertPaths nil returns nil",
			child:  &TLSConfig{},
			parent: &TLSConfig{},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Nil(t, result.RootCertPaths)
			},
		},
		{
			name:   "both parent and child RootCertPaths empty returns nil",
			child:  &TLSConfig{RootCertPaths: []string{}},
			parent: &TLSConfig{RootCertPaths: []string{}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Nil(t, result.RootCertPaths)
			},
		},
		{
			name:   "duplicate multi-CA overlap preserves parent order without duplicates",
			child:  &TLSConfig{RootCertPaths: []string{"a", "b", "c"}},
			parent: &TLSConfig{RootCertPaths: []string{"a", "b"}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Equal(t, []string{"a", "b", "c"}, result.RootCertPaths)
			},
		},
		{
			name:   "non-consecutive multi-CA overlap preserves parent order without duplicates",
			child:  &TLSConfig{RootCertPaths: []string{"c", "a", "b"}},
			parent: &TLSConfig{RootCertPaths: []string{"a", "b"}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Equal(t, []string{"a", "b", "c"}, result.RootCertPaths)
			},
		},
		{
			name:   "identical parent and child RootCertPaths are not duplicated",
			child:  &TLSConfig{RootCertPaths: []string{"a", "b"}},
			parent: &TLSConfig{RootCertPaths: []string{"a", "b"}},
			check: func(t *testing.T, result *TLSConfig) {
				t.Helper()
				require.Equal(t, []string{"a", "b"}, result.RootCertPaths)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			result := tc.child.InheritFrom(tc.parent)
			tc.check(t, result)
		})
	}
}

func TestTLSConfig_InheritFrom_RepeatedAndNoMutation(t *testing.T) {
	t.Parallel()

	const (
		parentCA1 = "parent-ca1.pem"
		parentCA2 = "parent-ca2.pem"
		childCA   = "child-ca.pem"
	)

	parent := &TLSConfig{RootCertPaths: []string{parentCA1, parentCA2}}
	child := &TLSConfig{RootCertPaths: []string{childCA}}

	first := child.InheritFrom(parent)
	second := first.InheritFrom(parent)

	want := []string{parentCA1, parentCA2, childCA}
	require.Equal(t, want, first.RootCertPaths)
	require.Equal(t, want, second.RootCertPaths)

	second.RootCertPaths[0] = "mutated.pem"
	require.Equal(t, []string{parentCA1, parentCA2}, parent.RootCertPaths)
	require.Equal(t, []string{childCA}, child.RootCertPaths)
	require.Equal(t, want, first.RootCertPaths)
}

func TestConfig_ResolveTLS_InheritsParent(t *testing.T) {
	t.Parallel()

	cfg := &Config{
		TLS: TLSConfig{
			Enabled:       boolPtr(true),
			RootCertPaths: []string{"root-ca.pem"},
		},
	}

	cfg.ResolveTLS()

	require.True(t, *cfg.TLS.Enabled)

	require.NotNil(t, cfg.Orderer.TLS)
	require.True(t, cfg.Orderer.TLS.IsEnabled())
	require.Equal(t, []string{"root-ca.pem"}, cfg.Orderer.TLS.RootCertPaths)

	require.NotNil(t, cfg.Queries.TLS)
	require.True(t, cfg.Queries.TLS.IsEnabled())
	require.Equal(t, []string{"root-ca.pem"}, cfg.Queries.TLS.RootCertPaths)

	require.NotNil(t, cfg.Notifications.TLS)
	require.True(t, cfg.Notifications.TLS.IsEnabled())
	require.Equal(t, []string{"root-ca.pem"}, cfg.Notifications.TLS.RootCertPaths)
}

func TestConfig_ResolveTLS_ServiceOverrides(t *testing.T) {
	t.Parallel()

	cfg := &Config{
		TLS: TLSConfig{
			Enabled:       boolPtr(true),
			RootCertPaths: []string{"parent-ca.pem"},
		},
		Orderer: OrdererConfig{
			EndpointServiceConfig: EndpointServiceConfig{
				TLS: &TLSConfig{RootCertPaths: []string{"orderer-ca.pem"}},
			},
		},
	}

	cfg.ResolveTLS()

	require.Equal(t, []string{"parent-ca.pem", "orderer-ca.pem"}, cfg.Orderer.TLS.RootCertPaths)
	require.True(t, cfg.Orderer.TLS.IsEnabled())

	require.Equal(t, []string{"parent-ca.pem"}, cfg.Queries.TLS.RootCertPaths)
	require.Equal(t, []string{"parent-ca.pem"}, cfg.Notifications.TLS.RootCertPaths)
}

func TestConfig_ResolveTLS_IdempotentRoundTrip(t *testing.T) {
	t.Parallel()

	cfg := &Config{
		TLS: TLSConfig{
			Enabled:       boolPtr(true),
			RootCertPaths: []string{"shared-ca1.pem", "shared-ca2.pem"},
		},
		Orderer: OrdererConfig{
			EndpointServiceConfig: EndpointServiceConfig{
				TLS: &TLSConfig{RootCertPaths: []string{"orderer-ca.pem"}},
			},
		},
	}

	cfg.ResolveTLS()
	cfg.ResolveTLS()
	cfg.ResolveTLS()

	require.Equal(
		t,
		[]string{"shared-ca1.pem", "shared-ca2.pem", "orderer-ca.pem"},
		cfg.Orderer.TLS.RootCertPaths,
	)
	require.Equal(t, []string{"shared-ca1.pem", "shared-ca2.pem"}, cfg.Queries.TLS.RootCertPaths)
	require.Equal(t, []string{"shared-ca1.pem", "shared-ca2.pem"}, cfg.Notifications.TLS.RootCertPaths)
}
