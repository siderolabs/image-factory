// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package schematic_test

import (
	"testing"

	"github.com/siderolabs/gen/xerrors"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/image-factory/pkg/schematic"
)

func TestID(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		expectedID string

		cfg schematic.Schematic
	}{
		{
			name:       "empty",
			cfg:        schematic.Schematic{},
			expectedID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba",
		},
		{
			name: "config1",
			cfg: schematic.Schematic{
				Customization: schematic.Customization{
					ExtraKernelArgs: []string{"noapic", "nolapic"},
				},
			},
			expectedID: "9cba8e32753f91a16c1837ab8abf356af021706ef284aef07380780177d9a06c",
		},
		{
			name: "meta",
			cfg: schematic.Schematic{
				Customization: schematic.Customization{
					Meta: []schematic.MetaValue{
						{
							Key:   0x0a,
							Value: "foo",
						},
					},
				},
			},
			expectedID: "d308a2a5ee2277bed5fbaa104fcbc8d59122abfa737df987a95b4ca763459a7f",
		},
		{
			name: "secureboot",
			cfg: schematic.Schematic{
				Customization: schematic.Customization{
					SecureBoot: schematic.SecureBootCustomization{
						IncludeWellKnownCertificates: true,
					},
				},
			},
			expectedID: "fa8e05f142a851d3ee568eb0a8e5841eaf6b0ebc8df9a63df16ac5ed2c04f3e6",
		},
		{
			name: "4k sector disk image",
			cfg: schematic.Schematic{
				Customization: schematic.Customization{
					DiskImage: schematic.DiskImageCustomization{
						SectorSize: 4096,
					},
				},
			},
			expectedID: "92833e9ddd9bb9e11b2464fa5525429f01866306d52ebd882ee08d7918f6d1ea",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			id, err := test.cfg.ID()
			require.NoError(t, err)

			require.Equal(t, test.expectedID, id)
		})
	}
}

func TestUnmarshalID(t *testing.T) {
	t.Parallel()

	for _, test := range []struct { //nolint:govet
		name       string
		cfg        []byte
		expectedID string
	}{
		{
			name:       "no customization 1",
			cfg:        []byte(`{}`),
			expectedID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba",
		},
		{
			name:       "no customization 2",
			cfg:        []byte(`customization: {}`),
			expectedID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba",
		},
		{
			name:       "no customization 2",
			cfg:        []byte(`customization: {"extraKernelArgs": []}`),
			expectedID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba",
		},
		{
			name:       "extra args 1",
			cfg:        []byte(`{"customization": {"extraKernelArgs": ["noapic", "nolapic"]}}`),
			expectedID: "9cba8e32753f91a16c1837ab8abf356af021706ef284aef07380780177d9a06c",
		},
		{
			name:       "extra args 2",
			cfg:        []byte(`{"customization": {"extraKernelArgs": ["noapic", "nolapic"], "systemExtensions": {}}}`),
			expectedID: "9cba8e32753f91a16c1837ab8abf356af021706ef284aef07380780177d9a06c",
		},
		{
			name:       "meta",
			cfg:        []byte(`{"customization": {"meta": [{"key": 10, "value": "foo"}], "extraKernelArgs": [], "systemExtensions": {}}}`),
			expectedID: "d308a2a5ee2277bed5fbaa104fcbc8d59122abfa737df987a95b4ca763459a7f",
		},
		{
			name:       "overlay",
			cfg:        []byte(`{"overlay": {"name": "rpi_generic", "image": "siderolabs/sbc-raspberrypi"}}`),
			expectedID: "ee21ef4a5ef808a9b7484cc0dda0f25075021691c8c09a276591eedb638ea1f9",
		},
		{
			name:       "overlay with empty customization",
			cfg:        []byte(`{"overlay": {"name": "rpi_generic", "image": "siderolabs/sbc-raspberrypi"},"customization":{}}`),
			expectedID: "ee21ef4a5ef808a9b7484cc0dda0f25075021691c8c09a276591eedb638ea1f9",
		},
		{
			name:       "secureboot customization",
			cfg:        []byte(`{"customization":{"secureboot": {"includeWellKnownCertificates": true}}}`),
			expectedID: "fa8e05f142a851d3ee568eb0a8e5841eaf6b0ebc8df9a63df16ac5ed2c04f3e6",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := schematic.Unmarshal(test.cfg)
			require.NoError(t, err)

			id, err := cfg.ID()
			require.NoError(t, err)

			require.Equal(t, test.expectedID, id)
		})
	}
}

func schematicWithSectorSize(size uint) schematic.Schematic {
	return schematic.Schematic{
		Customization: schematic.Customization{
			DiskImage: schematic.DiskImageCustomization{SectorSize: size},
		},
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		schematic   schematic.Schematic
		enterprise  bool
		expectError bool
	}{
		{
			name:        "non-enterprise/empty owner",
			enterprise:  false,
			schematic:   schematic.Schematic{},
			expectError: false,
		},
		{
			name:       "non-enterprise/with owner",
			enterprise: false,
			schematic: schematic.Schematic{
				Owner: "alice",
			},
			expectError: true,
		},
		{
			name:        "enterprise/empty owner", // our handlers will inject the owner from credentials in authorized requests, so this is valid
			enterprise:  true,
			schematic:   schematic.Schematic{},
			expectError: false,
		},
		{
			name:       "enterprise/with owner",
			enterprise: true,
			schematic: schematic.Schematic{
				Owner: "alice",
			},
			expectError: false,
		},
		{
			name:        "sector size 512",
			schematic:   schematicWithSectorSize(512),
			expectError: false,
		},
		{
			name:        "sector size 4096",
			schematic:   schematicWithSectorSize(4096),
			expectError: false,
		},
		{
			name:        "sector size smaller than GPT header",
			schematic:   schematicWithSectorSize(1),
			expectError: true,
		},
		{
			name:        "sector size not a real sector size",
			schematic:   schematicWithSectorSize(100),
			expectError: true,
		},
		{
			name:        "sector size huge",
			schematic:   schematicWithSectorSize(1 << 40),
			expectError: true,
		},
		{
			name:        "enterprise/sector size 4096",
			enterprise:  true,
			schematic:   schematicWithSectorSize(4096),
			expectError: false,
		},
		{
			name:        "enterprise/sector size invalid",
			enterprise:  true,
			schematic:   schematicWithSectorSize(1),
			expectError: true,
		},
		{
			name: "distinct extensions",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					SystemExtensions: schematic.SystemExtensions{
						OfficialExtensions: []string{"siderolabs/gvisor", "siderolabs/amd-ucode"},
					},
				},
			},
			expectError: false,
		},
		{
			name: "duplicate extensions",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					SystemExtensions: schematic.SystemExtensions{
						OfficialExtensions: []string{"siderolabs/gvisor", "siderolabs/amd-ucode", "siderolabs/gvisor"},
					},
				},
			},
			expectError: true,
		},
		{
			name: "embedded config valid yaml",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: "apiVersion: v1alpha1\nkind: HostnameConfig\nhostname: my-custom-hostname\n",
				},
			},
			expectError: false,
		},
		{
			name: "embedded config multi-document yaml",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: "version: v1alpha1\nmachine:\n  type: worker\n---\napiVersion: v1alpha1\nkind: HostnameConfig\nhostname: my-custom-hostname\n",
				},
			},
			expectError: false,
		},
		{
			name: "embedded config invalid yaml",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: "machine:\n  type: worker\n bad: indent\n",
				},
			},
			expectError: true,
		},
		{
			name: "embedded config invalid second document",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: "version: v1alpha1\n---\nkey: [unclosed\n",
				},
			},
			expectError: true,
		},
		{
			// the value used in the integration tests
			name: "embedded config with /n instead of newlines",
			schematic: schematic.Schematic{
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: "apiVersion: v1alpha1/nkind: HostnameConfig/nhostname: my-custom-hostname/nauto: off",
				},
			},
			expectError: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := test.schematic.Validate(test.enterprise)

			if test.expectError {
				require.Error(t, err)
				require.True(t, xerrors.TagIs[schematic.InvalidErrorTag](err))
			} else {
				require.NoError(t, err)
			}
		})
	}
}
