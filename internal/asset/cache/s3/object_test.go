// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package s3_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/siderolabs/image-factory/internal/asset/cache"
	"github.com/siderolabs/image-factory/internal/asset/cache/s3"
)

const (
	storedBucket = "boot-assets"
	storedPath   = "/boot-assets/assets/profile-id"
	storedETag   = "cached-etag"

	// storedContent is the object as it is stored: 11 bytes.
	storedContent = "asset-bytes"
)

// matchedETag is the storedETag as it travels in the headers of requests and responses.
const matchedETag = `"cached-etag"`

// objectRequest is a request the storage received.
type objectRequest struct {
	method    string
	path      string
	byteRange string
	ifMatch   string
}

// objectStorage serves one object as S3 does: a request for another version
// of the object, named by If-Match, is refused, and a byte range is answered
// with the requested part. It remembers the requests it received.
type objectStorage struct {
	requests []objectRequest
	mu       sync.Mutex
}

func (storage *objectStorage) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	storage.mu.Lock()
	storage.requests = append(storage.requests, objectRequest{
		method:    request.Method,
		path:      request.URL.Path,
		byteRange: request.Header.Get("Range"),
		ifMatch:   request.Header.Get("If-Match"),
	})
	storage.mu.Unlock()

	writer.Header().Set("ETag", matchedETag)
	writer.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))

	if version := request.Header.Get("If-Match"); version != "" && version != matchedETag {
		writer.WriteHeader(http.StatusPreconditionFailed)

		return
	}

	content, status := storedContent, http.StatusOK

	if byteRange := request.Header.Get("Range"); request.Method == http.MethodGet && byteRange != "" {
		bounds := strings.Split(strings.TrimPrefix(byteRange, "bytes="), "-")

		start, err := strconv.Atoi(bounds[0])
		if err != nil {
			refuseRange(writer)

			return
		}

		end := len(storedContent)

		if bounds[1] != "" {
			if end, err = strconv.Atoi(bounds[1]); err != nil {
				refuseRange(writer)

				return
			}

			end++ // The end of the range is inclusive.
		}

		if start > end || end > len(storedContent) {
			refuseRange(writer)

			return
		}

		content, status = storedContent[start:end], http.StatusPartialContent
		writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(storedContent)))
	}

	writer.Header().Set("Content-Length", strconv.Itoa(len(content)))
	writer.Header().Set("Content-Type", "application/octet-stream")
	writer.Header().Set("Content-Disposition", `attachment; filename="kernel-amd64"`)
	writer.WriteHeader(status)

	if request.Method == http.MethodGet {
		_, _ = io.WriteString(writer, content) //nolint:errcheck
	}
}

// refuseRange answers that the range does not fit the object.
func refuseRange(writer http.ResponseWriter) {
	writer.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(storedContent)))
	writer.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
}

// received returns the requests the storage received.
func (storage *objectStorage) received() []objectRequest {
	storage.mu.Lock()
	defer storage.mu.Unlock()

	return slices.Clone(storage.requests)
}

// referenceCache holds the reference to the stored object, as the registry cache does.
type referenceCache struct{}

func (referenceCache) Get(context.Context, string) (cache.BootAsset, error) {
	return storedReference{`{"etag":"` + storedETag + `"}`}, nil
}

func (referenceCache) Put(context.Context, string, cache.BootAsset, string) error {
	return nil
}

type storedReference struct {
	content string
}

func (reference storedReference) Size() int64 { return int64(len(reference.content)) }

func (reference storedReference) Reader() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(reference.content)), nil
}

func TestObjectAssetReadsByteRangesOfStoredObject(t *testing.T) {
	// The client signs its requests with credentials from the environment, as it does against a real storage.
	t.Setenv("AWS_ACCESS_KEY_ID", "test-access-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret-key")

	for _, test := range []struct {
		name      string
		want      string
		wantRange string
		offset    int64
		length    int64
	}{
		{
			name:   "whole object",
			length: int64(len(storedContent)),
			want:   storedContent,
		},
		{
			name:      "first byte",
			length:    1,
			want:      "a",
			wantRange: "bytes=0-0",
		},
		{
			name:      "to the end",
			offset:    2,
			length:    9,
			want:      "set-bytes",
			wantRange: "bytes=2-10",
		},
		{
			name:      "a part",
			offset:    2,
			length:    4,
			want:      "set-",
			wantRange: "bytes=2-5",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage := &objectStorage{}
			server := httptest.NewServer(storage)
			t.Cleanup(server.Close)

			assetCache, err := s3.New(zap.NewNop(), referenceCache{}, s3.Options{
				Bucket:   storedBucket,
				Endpoint: strings.TrimPrefix(server.URL, "http://"),
				Region:   "us-east-1",
				Insecure: true,
			})
			require.NoError(t, err)

			stored, err := assetCache.Get(t.Context(), "profile-id")
			require.NoError(t, err)
			require.Equal(t, int64(len(storedContent)), stored.Size())

			ranged, ok := stored.(cache.RangedAsset)
			require.True(t, ok, "an object streamed from the storage can be read from any offset")

			reader, err := ranged.RangeReader(test.offset, test.length)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			found := objectRequest{method: http.MethodHead, path: storedPath, ifMatch: matchedETag}
			require.Equal(t, []objectRequest{found}, storage.received(), "opening the reader must not reach the storage")

			got, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.Equal(t, test.want, string(got))

			// One bounded request: the storage sends nothing past the part.
			require.Equal(t, []objectRequest{found, {
				method:    http.MethodGet,
				path:      storedPath,
				byteRange: test.wantRange,
				ifMatch:   matchedETag,
			}}, storage.received())
		})
	}
}
