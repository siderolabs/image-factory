// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package schematic_test

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/siderolabs/talos/pkg/machinery/imager/imageropts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/image-factory/pkg/schematic"
)

// The tests in this file pin the exact bytes produced by Schematic.Marshal.
//
// The schematic ID is a hash of these bytes, so any change in the output (even if it is
// semantically equivalent YAML, e.g. a different quoting style) changes the IDs of the existing
// schematics, which in turn triggers unexpected upgrades of the machines using them.
//
// If a test fails after a YAML library update, do NOT update the expected values: the new version
// of the library is not compatible with the already issued schematic IDs.

// stabilityGoldens contains the expected documents for TestSchematicStability.
//
// They are kept out of the Go source, as trailing whitespace is significant in them,
// and it might be stripped from the raw strings when the source is formatted.
//
//go:embed testdata/stability/*.yaml
var stabilityGoldens embed.FS

// assertStable verifies that the schematic marshals to exactly the expected YAML,
// and that YAML (as stored by the factory) survives a round-trip.
func assertStable(t *testing.T, cfg *schematic.Schematic, expected string) {
	t.Helper()

	sum := sha256.Sum256([]byte(expected))
	expectedID := hex.EncodeToString(sum[:])

	data, err := cfg.Marshal()
	require.NoError(t, err)
	assert.Equal(t, expected, string(data), "schematic serialization changed, this breaks existing schematic IDs")

	id, err := cfg.ID()
	require.NoError(t, err)
	assert.Equal(t, expectedID, id)

	stored, err := schematic.Unmarshal([]byte(expected))
	require.NoError(t, err)
	assert.Equal(t, cfg, stored)

	id, err = stored.ID()
	require.NoError(t, err)
	assert.Equal(t, expectedID, id)
}

// TestStringStability covers the ways a string might be represented in YAML (plain, quoted, block).
func TestStringStability(t *testing.T) {
	t.Parallel()

	// longer than the usual line width, should not be folded
	longWords := strings.Repeat("word ", 39) + "word"
	longMapping := strings.Repeat("foo: bar, ", 20) + "foo"

	for _, test := range []struct {
		name     string
		value    string
		expected string
	}{
		{name: "empty", value: "", expected: `""`},
		{name: "plain", value: "foo", expected: "foo"},
		{name: "single space", value: " ", expected: "' '"},
		{name: "single newline", value: "\n", expected: `"\n"`},
		{name: "leading space", value: " foo", expected: "' foo'"},
		{name: "trailing space", value: "foo ", expected: "'foo '"},
		{name: "tab", value: "foo\tbar", expected: `"foo\tbar"`},
		{name: "multi-line", value: "foo\nbar\n", expected: "|\n            foo\n            bar"},
		{name: "multi-line without final newline", value: "foo\nbar", expected: "|-\n            foo\n            bar"},
		{name: "multi-line with extra final newlines", value: "foo\nbar\n\n", expected: "|+\n            foo\n            bar\n"},
		{name: "multi-line with blank lines", value: "foo\n\n\nbar\n", expected: "|\n            foo\n\n\n            bar"},
		{name: "multi-line with leading newline", value: "\nfoo\nbar\n", expected: "|\n\n            foo\n            bar"},
		{name: "multi-line with trailing space", value: "foo: \n  bar: baz\n", expected: "|\n            foo: \n              bar: baz"},
		{name: "multi-line with trailing space on the last line", value: "foo\nbar ", expected: "|-\n            foo\n            bar "},
		{name: "multi-line with whitespace-only line", value: "foo\n \nbar\n", expected: "|\n            foo\n             \n            bar"},
		{name: "multi-line with whitespace-only last line", value: "foo\nbar\n ", expected: "|-\n            foo\n            bar\n             "},
		{name: "multi-line with trailing tab", value: "foo\t\nbar\n", expected: "|\n            foo\t\n            bar"},
		{name: "multi-line with leading space", value: " foo\nbar\n", expected: "|2\n             foo\n            bar"},
		{name: "multi-line indented", value: "  foo\n  bar\n", expected: "|2\n              foo\n              bar"},
		{name: "multi-line with leading tab", value: "\tfoo\nbar\n", expected: "|2\n            \tfoo\n            bar"},
		{name: "multi-line with inner tab", value: "foo\n\tbar\n", expected: "|\n            foo\n            \tbar"},
		{name: "multi-line CRLF", value: "foo\r\nbar\r\n", expected: `"foo\r\nbar\r\n"`},
		{name: "carriage return", value: "foo\rbar", expected: `"foo\rbar"`},
		{name: "multi-line comment", value: "# foo\nbar: baz\n", expected: "|\n            # foo\n            bar: baz"},
		{name: "multi-line documents", value: "foo: bar\n---\nbar: baz\n", expected: "|\n            foo: bar\n            ---\n            bar: baz"},
		{name: "multi-line quotes", value: "'foo'\n\"bar\"\n", expected: "|\n            'foo'\n            \"bar\""},
		{name: "multi-line unicode", value: "é\n😀\n", expected: `"é\n\U0001F600\n"`},
		{name: "bool true", value: "true", expected: `"true"`},
		{name: "bool True", value: "True", expected: `"True"`},
		{name: "bool false", value: "false", expected: `"false"`},
		{name: "YAML 1.1 yes", value: "yes", expected: `"yes"`},
		{name: "YAML 1.1 no", value: "no", expected: `"no"`},
		{name: "YAML 1.1 on", value: "on", expected: `"on"`},
		{name: "YAML 1.1 off", value: "off", expected: `"off"`},
		{name: "YAML 1.1 y", value: "y", expected: `"y"`},
		{name: "YAML 1.1 n", value: "n", expected: `"n"`},
		{name: "YAML 1.1 NO", value: "NO", expected: `"NO"`},
		{name: "null", value: "null", expected: `"null"`},
		{name: "tilde", value: "~", expected: `"~"`},
		{name: "integer", value: "1", expected: `"1"`},
		{name: "signed integer", value: "+1", expected: `"+1"`},
		{name: "hex", value: "0x10", expected: `"0x10"`},
		{name: "octal", value: "0o10", expected: `"0o10"`},
		{name: "YAML 1.1 octal", value: "010", expected: `"010"`},
		{name: "binary", value: "0b1", expected: `"0b1"`},
		{name: "underscores", value: "1_000", expected: `"1_000"`},
		{name: "float", value: "1.5", expected: `"1.5"`},
		{name: "exponent", value: "1e3", expected: `"1e3"`},
		{name: "infinity", value: ".inf", expected: `".inf"`},
		{name: "not a number", value: ".nan", expected: `".nan"`},
		{name: "date", value: "2024-01-01", expected: `"2024-01-01"`},
		{name: "timestamp", value: "2024-01-01T00:00:00Z", expected: `"2024-01-01T00:00:00Z"`},
		{name: "sexagesimal time", value: "12:30:45", expected: `"12:30:45"`},
		{name: "sexagesimal", value: "190:20", expected: `"190:20"`},
		{name: "merge key", value: "<<", expected: `"<<"`},
		{name: "value key", value: "=", expected: "="},
		{name: "dash", value: "-", expected: "'-'"},
		{name: "document start", value: "---", expected: "'---'"},
		{name: "document end", value: "...", expected: "'...'"},
		{name: "sequence entry", value: "- foo", expected: "'- foo'"},
		{name: "mapping key", value: "? foo", expected: "'? foo'"},
		{name: "mapping", value: "foo: bar", expected: "'foo: bar'"},
		{name: "trailing colon", value: "foo:", expected: "'foo:'"},
		{name: "comment", value: "#foo", expected: "'#foo'"},
		{name: "trailing comment", value: "foo #bar", expected: "'foo #bar'"},
		{name: "inner hash", value: "foo#bar", expected: "foo#bar"},
		{name: "flow sequence", value: "[foo]", expected: "'[foo]'"},
		{name: "flow mapping", value: "{foo: bar}", expected: "'{foo: bar}'"},
		{name: "JSON", value: `{"foo":["1.2.3.4"]}`, expected: `'{"foo":["1.2.3.4"]}'`},
		{name: "comma", value: "foo, bar", expected: "foo, bar"},
		{name: "alias", value: "*foo", expected: "'*foo'"},
		{name: "anchor", value: "&foo", expected: "'&foo'"},
		{name: "tag", value: "!foo", expected: "'!foo'"},
		{name: "literal indicator", value: "|", expected: "'|'"},
		{name: "folded indicator", value: "> foo", expected: "'> foo'"},
		{name: "directive", value: "%foo", expected: "'%foo'"},
		{name: "reserved at", value: "@foo", expected: "'@foo'"},
		{name: "reserved backtick", value: "`foo`", expected: "'`foo`'"},
		{name: "single quoted", value: "'foo'", expected: "'''foo'''"},
		{name: "double quoted", value: `"foo"`, expected: `'"foo"'`},
		{name: "apostrophe", value: "it's", expected: "it's"},
		{name: "backslash", value: `foo\bar`, expected: `foo\bar`},
		{name: "escaped newline", value: `foo\nbar`, expected: `foo\nbar`},
		{name: "unicode", value: "é日本", expected: "é日本"}, //nolint:gosmopolitan // intended value
		{name: "emoji", value: "😀", expected: `"\U0001F600"`},
		{name: "non-breaking space", value: "\u00a0", expected: "\u00a0"},
		{name: "byte order mark", value: "\ufefffoo", expected: `"\uFEFF\x66\x6F\x6F"`},
		{name: "next line", value: "foo\u0085bar", expected: `"foo\Nbar"`},
		{name: "line separator", value: "foo\u2028bar", expected: "'foo\u2028            bar'"},
		{name: "zero-width space", value: "foo\u200bbar", expected: "foo\u200bbar"},
		{name: "NUL", value: "foo\x00bar", expected: `"foo\0bar"`},
		{name: "escape", value: "foo\x1bbar", expected: `"foo\ebar"`},
		{name: "delete", value: "foo\x7fbar", expected: `"foo\x7Fbar"`},
		{name: "invalid UTF-8", value: "\xff\xfe", expected: "!!binary //4="},
		{name: "long words", value: longWords, expected: longWords},
		{name: "long words multi-line", value: longWords + "\nfoo\n", expected: "|\n            " + longWords + "\n            foo"},
		{name: "long quoted", value: longMapping, expected: "'" + longMapping + "'"},
		{name: "kernel arg console", value: "console=ttyS0,115200n8", expected: "console=ttyS0,115200n8"},
		{name: "kernel arg removal", value: "-console", expected: "-console"},
		{name: "kernel arg ip", value: "ip=192.0.2.2::192.0.2.1:255.255.255.0::eth0:off", expected: "ip=192.0.2.2::192.0.2.1:255.255.255.0::eth0:off"},
		{name: "kernel arg quoted", value: `foo="bar baz"`, expected: `foo="bar baz"`},
		{name: "kernel arg URL", value: "talos.config=https://example.com/?a=b&c=${uuid}", expected: "talos.config=https://example.com/?a=b&c=${uuid}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assertStable(
				t,
				&schematic.Schematic{
					Customization: schematic.Customization{
						Meta: []schematic.MetaValue{{Key: 12, Value: test.value}},
					},
				},
				"customization:\n    meta:\n        - key: 12\n          value: "+test.expected+"\n",
			)
		})
	}
}

// TestSchematicStability covers the layout of the document: field order, indentation, omitted fields,
// and strings in each of the fields, as the string representation depends on the nesting.
func TestSchematicStability(t *testing.T) {
	t.Parallel()

	const multiline = "foo: \n  bar: baz\n"

	for _, test := range []struct {
		name   string
		golden string
		cfg    schematic.Schematic
	}{
		{
			name:   "all fields",
			golden: "all-fields.yaml",
			cfg: schematic.Schematic{
				Owner: "alice",
				Overlay: schematic.Overlay{
					Image: "siderolabs/sbc-raspberrypi",
					Name:  "rpi_generic",
					Options: map[string]any{
						"configTxt": "dtoverlay=foo\n",
					},
				},
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: "apiVersion: v1alpha1\nkind: HostnameConfig\nhostname: foo\n---\nmachine: {}\n",
					ExtraKernelArgs:              []string{"-console", "console=ttyS0,115200n8", "net.ifnames=0"},
					Meta: []schematic.MetaValue{
						{Key: 10, Value: `{"externalIPs":["192.0.2.1"]}`},
						{Key: 12, Value: "foo:\n  bar: baz\n"},
					},
					SystemExtensions: schematic.SystemExtensions{
						OfficialExtensions: []string{"siderolabs/gvisor", "siderolabs/amd-ucode"},
					},
					Bootloader: imageropts.BootLoaderKindSDBoot,
					SecureBoot: schematic.SecureBootCustomization{
						EnrollKeys:                   "force",
						IncludeWellKnownCertificates: true,
					},
					DiskImage: schematic.DiskImageCustomization{SectorSize: 4096},
				},
			},
		},
		{
			name:   "enroll keys off",
			golden: "enroll-keys-off.yaml",
			cfg: schematic.Schematic{
				Customization: schematic.Customization{
					SecureBoot: schematic.SecureBootCustomization{EnrollKeys: "off"},
				},
			},
		},
		{
			name:   "multi-line strings with trailing space",
			golden: "multi-line-strings-with-trailing-space.yaml",
			cfg: schematic.Schematic{
				Owner:   multiline,
				Overlay: schematic.Overlay{Options: map[string]any{"list": []any{multiline}, "value": multiline}},
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: multiline,
					ExtraKernelArgs:              []string{multiline},
				},
			},
		},
		{
			name:   "multi-line strings with leading space",
			golden: "multi-line-strings-with-leading-space.yaml",
			cfg: schematic.Schematic{
				Overlay: schematic.Overlay{Options: map[string]any{"list": []any{" foo\nbar\n"}, "value": " foo\nbar\n"}},
				Customization: schematic.Customization{
					EmbeddedMachineConfiguration: " foo\nbar\n",
					ExtraKernelArgs:              []string{" foo\nbar\n"},
				},
			},
		},
		{
			name:   "overlay option keys",
			golden: "overlay-option-keys.yaml",
			cfg: schematic.Schematic{
				Overlay: schematic.Overlay{Options: map[string]any{
					"":     1,
					"1":    1,
					"B":    1,
					"a":    1,
					"a 1":  1,
					"a-1":  1,
					"a.1":  1,
					"a1":   1,
					"a10":  1,
					"a2":   1,
					"a_1":  1,
					"b":    1,
					"b: c": 1,
					"on":   1,
					"true": 1,
					"é":    1,
				}},
			},
		},
		{
			name:   "overlay option values",
			golden: "overlay-option-values.yaml",
			cfg: schematic.Schematic{
				Overlay: schematic.Overlay{Options: map[string]any{
					"bool":       true,
					"emptyList":  []any{},
					"emptyMap":   map[string]any{},
					"float":      1.5,
					"floatLarge": 1e21,
					"floatSmall": 1e-7,
					"int":        -42,
					"intLarge":   1 << 40,
					"list":       []any{"foo", 1, []any{"bar", "baz"}, map[string]any{"a": 1, "b": 2}},
					"map":        map[string]any{"nested": map[string]any{"foo": "bar"}},
					"null":       nil,
					"string":     "yes",
				}},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			expected, err := stabilityGoldens.ReadFile("testdata/stability/" + test.golden)
			require.NoError(t, err)

			assertStable(t, &test.cfg, string(expected))
		})
	}
}
