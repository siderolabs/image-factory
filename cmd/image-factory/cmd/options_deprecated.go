// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cmd

import (
	"log/slog"
	"slices"
	"strings"

	"github.com/knadh/koanf/v2"
)

// InitConfigDeprecated applies legacy settings when their replacements are absent.
func InitConfigDeprecated(k *koanf.Koanf, opts *Options) error {
	// Environment providers lowercase keys; file providers preserve their spelling.
	var (
		enterpriseKey  string
		hasReplacement bool
	)

	isExtraExtensions := func(key string) bool { return strings.EqualFold(key, "extraExtensions") }

	for _, key := range k.MapKeys("") {
		switch {
		case strings.EqualFold(key, "artifacts"):
			hasReplacement = slices.ContainsFunc(k.MapKeys(key), isExtraExtensions)
		case strings.EqualFold(key, "enterprise"):
			enterpriseKey = key
		}
	}

	if enterpriseKey != "" && slices.ContainsFunc(k.MapKeys(enterpriseKey), isExtraExtensions) {
		slog.Warn("enterprise.extraExtensions is deprecated; use artifacts.extraExtensions instead")

		if hasReplacement {
			return nil
		}

		var legacy struct {
			ExtraExtensions ExtraExtensionsOptions `koanf:"extraExtensions"`
		}

		if err := k.Unmarshal(enterpriseKey, &legacy); err != nil {
			return err
		}

		opts.Artifacts.ExtraExtensions = legacy.ExtraExtensions
	}

	return nil
}
