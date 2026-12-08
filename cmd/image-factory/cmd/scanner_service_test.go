// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

//go:build enterprise

package cmd //nolint:testpackage // exercises the scanner startup path without starting a factory

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

func TestDisabledScannerDoesNotInitialize(t *testing.T) {
	opts := DefaultOptions
	opts.Enterprise.Scanner.Enabled = false
	// An invalid update schedule would fail if the builder were initialized.
	opts.Enterprise.Scanner.DatabaseUpdateAt = "not-a-time"

	plugin, err := buildScannerPlugin(t.Context(), new(errgroup.Group), zap.NewNop(), nil, nil, nil, nil, opts)
	require.NoError(t, err)
	require.Nil(t, plugin)
}

func TestEnabledScannerValidatesBuilder(t *testing.T) {
	opts := DefaultOptions
	opts.Enterprise.Scanner.Enabled = true
	opts.Enterprise.Scanner.DatabaseUpdateAt = "not-a-time"

	plugin, err := buildScannerPlugin(t.Context(), new(errgroup.Group), zap.NewNop(), nil, nil, nil, nil, opts)
	require.Error(t, err)
	require.Nil(t, plugin)
}

func TestFrontendScannerAdvertisementFollowsConfiguration(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			opts := DefaultOptions
			opts.Enterprise.Scanner.Enabled = enabled

			frontendOpts, err := buildFrontendOptions(nil, nil, opts)
			require.NoError(t, err)
			require.Equal(t, enabled, frontendOpts.ScannerEnabled)
		})
	}
}
