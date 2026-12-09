// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package asset

import (
	"fmt"
	"io"
	"os"
	"runtime"
)

// tmpDir holds a generates boot asset in a temporary directory.
type tmpDir struct {
	directoryPath string
	assetPath     string
	size          int64
}

// Check interface.
var (
	_ BootAsset       = (*tmpDir)(nil)
	_ RangedBootAsset = (*tmpDir)(nil)
)

// newTmpDir creates a new temporary directory to hold the boot asset.
func newTmpDir() (*tmpDir, error) {
	dir, err := os.MkdirTemp("", "talos-asset")
	if err != nil {
		return nil, fmt.Errorf("failed to create temporary directory: %w", err)
	}

	t := &tmpDir{
		directoryPath: dir,
	}

	runtime.SetFinalizer(t, func(t *tmpDir) {
		t.cleanup() //nolint:errcheck
	})

	return t, nil
}

// Size returns the size of the boot asset.
func (t *tmpDir) Size() int64 {
	return t.size
}

// Reader returns a reader for the boot asset.
func (t *tmpDir) Reader() (io.ReadCloser, error) {
	return os.Open(t.assetPath)
}

// RangeReader returns the file of the boot asset positioned at offset.
//
// The file itself is returned, not a reader limited to length, so the caller's
// copy to a connection can use sendfile.
func (t *tmpDir) RangeReader(offset, _ int64) (io.ReadCloser, error) {
	f, err := os.Open(t.assetPath)
	if err != nil {
		return nil, err
	}

	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		f.Close() //nolint:errcheck

		return nil, err
	}

	return f, nil
}

// cleanup releases the boot asset.
func (t *tmpDir) cleanup() error {
	return os.RemoveAll(t.directoryPath)
}
