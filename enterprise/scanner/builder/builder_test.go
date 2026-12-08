// Copyright (c) 2026 Sidero Labs, Inc.
//
// Use of this software is governed by the Business Source License
// included in the LICENSE file.

//go:build enterprise

package builder //nolint:testpackage // exercises internal VEX plumbing without initializing the Grype database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDBConfigAgeLimit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		maxAge   time.Duration
		validate bool
	}{
		{name: "configured limit", maxAge: 120 * time.Hour, validate: true},
		{name: "zero disables age validation", maxAge: 0, validate: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, cfg := dbConfig(Options{DatabaseMaxAge: tc.maxAge})
			assert.Equal(t, tc.maxAge, cfg.MaxAllowedBuiltAge)
			assert.Equal(t, tc.validate, cfg.ValidateAge)
		})
	}
}

type recordingVEXSource struct {
	versionTag    string
	kernelVersion string
	response      []byte
}

func (source *recordingVEXSource) BuildForKernel(_ context.Context, versionTag, kernelVersion string) ([]byte, error) {
	source.versionTag = versionTag
	source.kernelVersion = kernelVersion

	return source.response, nil
}

func TestBuildVEXUsesKernelVersionFromSPDX(t *testing.T) {
	t.Parallel()

	source := &recordingVEXSource{response: []byte("vex")}
	builder := &Builder{vexSource: source}

	result, err := builder.buildVEX(
		t.Context(),
		"v1.14.0",
		[]byte(`{"packages":[{"name":"kernel","versionInfo":"6.18"}]}`),
	)
	require.NoError(t, err)

	assert.Equal(t, []byte("vex"), result)
	assert.Equal(t, "v1.14.0", source.versionTag)
	assert.Equal(t, "6.18.0", source.kernelVersion)
}

func TestBuildVEXRejectsMissingKernel(t *testing.T) {
	t.Parallel()

	builder := &Builder{vexSource: &recordingVEXSource{}}

	_, err := builder.buildVEX(t.Context(), "v1.14.0", []byte(`{"packages":[]}`))
	require.ErrorContains(t, err, "kernel package is missing from Talos SBOM")
}
