// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/siderolabs/image-factory/internal/asset"
)

// errRangeNotSatisfiable is returned for a byte range which does not overlap the asset.
var errRangeNotSatisfiable = errors.New("range not satisfiable")

// serveRanged serves an asset which can be read from any offset, answering a GET
// with a single byte range with that part of the asset.
//
// Only the requested part is opened, so an object storage is asked for exactly
// the bytes of the response. A HEAD request does not open the asset.
//
// The status is on the wire already when the storage fails while the content is
// served, so the error of the copy can only be reported.
func serveRanged(writer http.ResponseWriter, request *http.Request, ranged asset.RangedBootAsset) error {
	size := ranged.Size()
	header := writer.Header()

	header.Set("Accept-Ranges", "bytes")

	offset, length, status := int64(0), size, http.StatusOK

	if request.Method == http.MethodGet {
		start, n, partial, err := byteRange(request, size)

		switch {
		case err != nil:
			header.Del("Content-Type")
			header.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			writer.WriteHeader(http.StatusRequestedRangeNotSatisfiable)

			return nil
		case partial:
			offset, length, status = start, n, http.StatusPartialContent
			header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, size))
		}
	}

	header.Set("Content-Length", strconv.FormatInt(length, 10))

	if request.Method == http.MethodHead {
		writer.WriteHeader(status)

		return nil
	}

	reader, err := ranged.RangeReader(offset, length)
	if err != nil {
		return err
	}

	defer reader.Close() //nolint:errcheck

	writer.WriteHeader(status)

	// io.CopyN keeps a local file visible to sendfile.
	_, err = io.CopyN(writer, reader, length)

	return err
}

// byteRange returns the part of an asset of the given size a GET request asks for.
//
// partial is false when the whole asset is served. A server may ignore a Range
// header (RFC 9110, section 14.2), and this one does for a header which is not
// a single valid range in bytes (the unit is case-insensitive), and for a
// request with If-Range: the route has no validators to compare it with.
// errRangeNotSatisfiable is returned for a valid range which does not overlap
// the asset.
//
// ponytail: several ranges are served as the whole asset, since each part would cost
// one more request to the storage. Merge them into one bounded read if a client needs them.
func byteRange(request *http.Request, size int64) (offset, length int64, partial bool, err error) {
	unit, spec, found := strings.Cut(request.Header.Get("Range"), "=")
	if !found || !strings.EqualFold(strings.TrimSpace(unit), "bytes") || request.Header.Get("If-Range") != "" {
		return 0, 0, false, nil
	}

	first, last, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found {
		return 0, 0, false, nil
	}

	if first == "" { // suffix range: the last bytes of the asset.
		n, ok := parseBytePos(last)
		if !ok {
			return 0, 0, false, nil
		}

		if n == 0 || size == 0 {
			return 0, 0, false, errRangeNotSatisfiable
		}

		length = min(n, size)

		return size - length, length, true, nil
	}

	start, ok := parseBytePos(first)
	if !ok {
		return 0, 0, false, nil
	}

	end := size - 1

	if last != "" {
		lastByte, ok := parseBytePos(last)
		if !ok || lastByte < start {
			return 0, 0, false, nil
		}

		end = min(lastByte, end)
	}

	if start >= size {
		return 0, 0, false, errRangeNotSatisfiable
	}

	return start, end - start + 1, true, nil
}

// parseBytePos parses a position of a byte range: digits only, no sign.
func parseBytePos(s string) (int64, bool) {
	n, err := strconv.ParseUint(s, 10, 63)

	return int64(n), err == nil
}
