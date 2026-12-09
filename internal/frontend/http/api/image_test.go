// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/julienschmidt/httprouter"
	talosprofile "github.com/siderolabs/talos/pkg/imager/profile"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/image-factory/internal/asset"
	httpapi "github.com/siderolabs/image-factory/internal/frontend/http/api"
)

func TestImageHandlerServesResolvedAsset(t *testing.T) {
	t.Parallel()

	externalPXEURL := mustParseURL(t, "https://pxe.example.com")
	service := &imageService{
		resolved: asset.ResolvedImage{
			Asset:    imageAsset{content: "asset"},
			Path:     "kernel-amd64",
			Filename: "talos-kernel",
		},
	}
	handler := httpapi.NewImageHandler(service, httpapi.ImageHandlerOptions{ExternalPXEURL: externalPXEURL})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/schematic-id/v1.9.0/kernel-amd64", nil)
	response := httptest.NewRecorder()
	params := httprouter.Params{
		{Key: "schematic", Value: "schematic-id"},
		{Key: "version", Value: "v1.9.0"},
		{Key: "path", Value: "kernel-amd64"},
	}

	err := handler.Serve(t.Context(), response, request, params)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "asset", response.Body.String())
	require.Equal(t, "5", response.Header().Get("Content-Length"))
	require.Equal(t, "application/octet-stream", response.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="talos-kernel"`, response.Header().Get("Content-Disposition"))
	require.Equal(t, "schematic-id", service.request.SchematicID)
	require.Equal(t, "v1.9.0", service.request.Version)
	require.Equal(t, "kernel-amd64", service.request.Path)
}

func TestImageHandlerOpensBodyBeforeSuccessAndKeepsHEADReaderFree(t *testing.T) {
	t.Parallel()

	readerErr := errors.New("reader unavailable")

	for _, test := range []struct {
		method     string
		wantError  bool
		wantStatus int
	}{
		{method: http.MethodGet, wantError: true},
		{method: http.MethodHead, wantStatus: http.StatusOK},
	} {
		t.Run(test.method, func(t *testing.T) {
			t.Parallel()

			service := &imageService{resolved: asset.ResolvedImage{
				Asset:    imageAsset{readerErr: readerErr},
				Path:     "kernel-amd64",
				Filename: "kernel-amd64",
			}}
			handler := httpapi.NewImageHandler(service, httpapi.ImageHandlerOptions{})
			writer := &statusTrackingWriter{header: http.Header{}}
			request := httptest.NewRequestWithContext(t.Context(), test.method, "/image/id/v1/kernel-amd64", nil)

			err := handler.Serve(t.Context(), writer, request, nil)
			if test.wantError {
				require.ErrorIs(t, err, readerErr)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, test.wantStatus, writer.status)
		})
	}
}

func TestImageHandlerServesGeneratedSidecar(t *testing.T) {
	t.Parallel()

	service := &imageService{resolved: asset.ResolvedImage{
		Generated: &asset.GeneratedArtifact{
			Content:     []byte("checksum  kernel-amd64\n"),
			ContentType: "text/plain; charset=utf-8",
			Filename:    "kernel-amd64.sha256",
		},
	}}
	handler := httpapi.NewImageHandler(service, httpapi.ImageHandlerOptions{})

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/id/v1/kernel-amd64.sha256", nil)
	response := httptest.NewRecorder()

	require.NoError(t, handler.Serve(t.Context(), response, request, httprouter.Params{}))
	require.Equal(t, "checksum  kernel-amd64\n", response.Body.String())
	require.Equal(t, "text/plain; charset=utf-8", response.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="kernel-amd64.sha256"`, response.Header().Get("Content-Disposition"))
}

func TestImageHandlerRedirectsResolvedAsset(t *testing.T) {
	t.Parallel()

	service := &imageService{resolved: asset.ResolvedImage{RedirectURL: "https://cdn.example.com/kernel-amd64"}}
	handler := httpapi.NewImageHandler(service, httpapi.ImageHandlerOptions{})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/id/v1.9.0/kernel-amd64", nil)
	response := httptest.NewRecorder()

	err := handler.Serve(t.Context(), response, request, httprouter.Params{
		{Key: "schematic", Value: "id"},
		{Key: "version", Value: "v1.9.0"},
		{Key: "path", Value: "kernel-amd64"},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, response.Code)
	require.Equal(t, "https://cdn.example.com/kernel-amd64", response.Header().Get("Location"))
	require.True(t, service.request.AllowRedirect)
}

func TestPXEHandlerRendersResolvedScript(t *testing.T) {
	t.Parallel()

	service := &imageService{
		resolvedPXE: asset.ResolvedPXE{
			Profile: talosprofile.Profile{Platform: "metal", Arch: "amd64"},
			Cmdline: []byte("console=ttyS0"),
			Version: "v1.9.0",
		},
	}
	handler := httpapi.NewPXEHandler(service, httpapi.PXEHandlerOptions{
		ExternalPXEURL: mustParseURL(t, "https://pxe.example.com"),
	})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/pxe/schematic-id/1.9.0/metal-amd64", nil)
	response := httptest.NewRecorder()
	params := httprouter.Params{
		{Key: "schematic", Value: "schematic-id"},
		{Key: "version", Value: "1.9.0"},
		{Key: "path", Value: "metal-amd64"},
	}

	err := handler.Serve(t.Context(), response, request, params)
	require.NoError(t, err)
	require.Contains(t, response.Body.String(), "console=ttyS0")
	require.Contains(t, response.Body.String(), "https://pxe.example.com/image/schematic-id/v1.9.0/kernel-amd64")
	require.Equal(t, "public, max-age=3600", response.Header().Get("Cache-Control"))
}

func TestImageHandlerDisablesRedirectForCaseInsensitiveExternalHost(t *testing.T) {
	t.Parallel()

	service := &imageService{resolved: asset.ResolvedImage{
		Asset:    imageAsset{content: "asset"},
		Filename: "kernel-amd64",
	}}
	handler := httpapi.NewImageHandler(service, httpapi.ImageHandlerOptions{
		ExternalPXEURL: &url.URL{Host: "PXE.EXAMPLE.COM:443"},
	})

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/id/v1/kernel-amd64", nil)
	request.Host = "pxe.example.com:443"

	require.NoError(t, handler.Serve(t.Context(), httptest.NewRecorder(), request, httprouter.Params{}))
	require.False(t, service.request.AllowRedirect)
}

type imageService struct {
	request     asset.ImageRequest
	resolved    asset.ResolvedImage
	resolvedPXE asset.ResolvedPXE
}

func (service *imageService) Resolve(_ context.Context, request asset.ImageRequest) (asset.ResolvedImage, error) {
	service.request = request

	return service.resolved, nil
}

func (service *imageService) ResolvePXE(context.Context, asset.PXERequest) (asset.ResolvedPXE, error) {
	return service.resolvedPXE, nil
}

type statusTrackingWriter struct {
	header   http.Header
	writeErr error // makes every write of the body fail, like a client which went away.
	status   int
}

func (writer *statusTrackingWriter) Header() http.Header { return writer.header }

func (writer *statusTrackingWriter) Write(content []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}

	if writer.writeErr != nil {
		return 0, writer.writeErr
	}

	return len(content), nil
}

func (writer *statusTrackingWriter) WriteHeader(status int) { writer.status = status }

type imageAsset struct {
	readerErr error
	content   string
}

func (asset imageAsset) Size() int64 { return int64(len(asset.content)) }

func (asset imageAsset) Reader() (io.ReadCloser, error) {
	if asset.readerErr != nil {
		return nil, asset.readerErr
	}

	return io.NopCloser(strings.NewReader(asset.content)), nil
}

func mustParseURL(t *testing.T, rawURL string) *url.URL {
	t.Helper()

	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)

	return parsed
}

// span is one part of a rangedImageAsset that was opened.
type span struct {
	offset int64
	length int64
}

// rangedImageAsset can be read from any offset, and remembers what was asked of it.
type rangedImageAsset struct {
	content string
	openErr error // opening a reader fails.
	readErr error // reading a reader fails.
	opened  []span
	closed  int // times a reader was closed.
}

func (a *rangedImageAsset) Size() int64 { return int64(len(a.content)) }

func (a *rangedImageAsset) Reader() (io.ReadCloser, error) {
	return nil, errors.New("Reader must not be called for a ranged asset")
}

func (a *rangedImageAsset) RangeReader(offset, length int64) (io.ReadCloser, error) {
	a.opened = append(a.opened, span{offset: offset, length: length})

	if a.openErr != nil {
		return nil, a.openErr
	}

	return &rangedReader{Reader: strings.NewReader(a.content[offset:]), asset: a}, nil
}

type rangedReader struct {
	*strings.Reader
	asset *rangedImageAsset
}

func (r *rangedReader) Read(p []byte) (int, error) {
	if r.asset.readErr != nil {
		return 0, r.asset.readErr
	}

	return r.Reader.Read(p)
}

func (r *rangedReader) Close() error {
	r.asset.closed++

	return nil
}

// newRangedImageHandler returns a handler which serves the given asset as a kernel.
func newRangedImageHandler(ranged *rangedImageAsset) *httpapi.ImageHandler {
	return httpapi.NewImageHandler(&imageService{resolved: asset.ResolvedImage{
		Asset:    ranged,
		Path:     "kernel-amd64",
		Filename: "kernel-amd64",
	}}, httpapi.ImageHandlerOptions{})
}

func TestImageHandlerServesByteRangesOfRangedAsset(t *testing.T) {
	t.Parallel()

	const content = "asset-bytes" // 11 bytes.

	for _, test := range []struct {
		headers          map[string]string
		name             string
		wantBody         string
		wantContentRange string
		wantLength       string
		wantStatus       int
	}{
		{
			name: "no range",
		},
		{
			name:             "range",
			headers:          map[string]string{"Range": "bytes=2-5"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         "set-",
			wantContentRange: "bytes 2-5/11",
		},
		{
			name:             "range without end",
			headers:          map[string]string{"Range": "bytes=8-"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         "tes",
			wantContentRange: "bytes 8-10/11",
		},
		{
			name:             "range past the end is cut",
			headers:          map[string]string{"Range": "bytes=8-100"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         "tes",
			wantContentRange: "bytes 8-10/11",
		},
		{
			name:             "first byte",
			headers:          map[string]string{"Range": "bytes=0-0"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         "a",
			wantContentRange: "bytes 0-0/11",
		},
		{
			name:             "suffix range",
			headers:          map[string]string{"Range": "bytes=-4"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         "ytes",
			wantContentRange: "bytes 7-10/11",
		},
		{
			name:             "suffix range longer than the asset",
			headers:          map[string]string{"Range": "bytes=-100"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         content,
			wantContentRange: "bytes 0-10/11",
		},
		{
			name:             "range unit in another case is served",
			headers:          map[string]string{"Range": "Bytes=2-5"},
			wantStatus:       http.StatusPartialContent,
			wantBody:         "set-",
			wantContentRange: "bytes 2-5/11",
		},
		{
			name:             "range starting past the end",
			headers:          map[string]string{"Range": "bytes=100-200"},
			wantStatus:       http.StatusRequestedRangeNotSatisfiable,
			wantContentRange: "bytes */11",
		},
		{
			name:             "empty suffix range",
			headers:          map[string]string{"Range": "bytes=-0"},
			wantStatus:       http.StatusRequestedRangeNotSatisfiable,
			wantContentRange: "bytes */11",
		},
		// Everything below is not a single valid range in bytes, so the whole asset is served.
		{
			name:    "range in another unit",
			headers: map[string]string{"Range": "items=2-3"},
		},
		{
			name:    "range without a unit",
			headers: map[string]string{"Range": "items"},
		},
		{
			name:    "unit without a range",
			headers: map[string]string{"Range": "bytes"},
		},
		{
			name:    "several ranges",
			headers: map[string]string{"Range": "bytes=0-1,4-5"},
		},
		{
			name:    "reversed range",
			headers: map[string]string{"Range": "bytes=5-2"},
		},
		{
			name:    "signed range",
			headers: map[string]string{"Range": "bytes=+2-5"},
		},
		{
			name:    "range with If-Range",
			headers: map[string]string{"Range": "bytes=2-5", "If-Range": `"tag"`},
		},
		{
			name:    "preconditions are ignored",
			headers: map[string]string{"If-Match": `"tag"`, "If-None-Match": "*"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if test.wantStatus == 0 {
				test.wantStatus, test.wantBody = http.StatusOK, content
			}

			if test.wantBody != "" {
				test.wantLength = strconv.Itoa(len(test.wantBody))
			}

			ranged := &rangedImageAsset{content: content}

			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/schematic-id/v1.9.0/kernel-amd64", nil)
			for name, value := range test.headers {
				request.Header.Set(name, value)
			}

			response := httptest.NewRecorder()

			require.NoError(t, newRangedImageHandler(ranged).Serve(t.Context(), response, request, nil))
			require.Equal(t, test.wantStatus, response.Code)
			require.Equal(t, "bytes", response.Header().Get("Accept-Ranges"))
			require.Equal(t, test.wantContentRange, response.Header().Get("Content-Range"))
			require.Equal(t, test.wantLength, response.Header().Get("Content-Length"))
			require.Equal(t, test.wantBody, response.Body.String())

			if test.wantBody == "" {
				require.Empty(t, ranged.opened, "a refused range must not open the asset")

				return
			}

			require.Equal(t, "application/octet-stream", response.Header().Get("Content-Type"))
			require.Equal(t, `attachment; filename="kernel-amd64"`, response.Header().Get("Content-Disposition"))

			// Exactly the bytes of the response are asked for, with one reader.
			require.Len(t, ranged.opened, 1)

			part := ranged.opened[0]
			require.Equal(t, test.wantBody, content[part.offset:part.offset+part.length])
			require.Equal(t, 1, ranged.closed, "the reader must be closed after the response")
		})
	}
}

func TestImageHandlerAnswersHEADWithoutOpeningRangedAsset(t *testing.T) {
	t.Parallel()

	for _, headers := range []map[string]string{
		nil,
		{"Range": "bytes=2-5"}, // RFC 9110 defines range handling for GET only.
		{"If-None-Match": "*"},
	} {
		// An asset which cannot be opened proves that HEAD does not open it.
		ranged := &rangedImageAsset{content: "asset-bytes", openErr: errors.New("reader unavailable")}

		request := httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/image/schematic-id/v1.9.0/kernel-amd64", nil)
		for name, value := range headers {
			request.Header.Set(name, value)
		}

		response := httptest.NewRecorder()

		require.NoError(t, newRangedImageHandler(ranged).Serve(t.Context(), response, request, nil))
		require.Equal(t, http.StatusOK, response.Code)
		require.Equal(t, "11", response.Header().Get("Content-Length"))
		require.Equal(t, "bytes", response.Header().Get("Accept-Ranges"))
		require.Empty(t, response.Header().Get("Content-Range"))
		require.Empty(t, response.Body.String())
		require.Empty(t, ranged.opened, "HEAD must not open the asset")
	}
}

func TestImageHandlerServesWholeAssetWithoutRangeSupport(t *testing.T) {
	t.Parallel()

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()

			handler := httpapi.NewImageHandler(&imageService{resolved: asset.ResolvedImage{
				Asset:    imageAsset{content: "asset"},
				Path:     "kernel-amd64",
				Filename: "kernel-amd64",
			}}, httpapi.ImageHandlerOptions{})

			request := httptest.NewRequestWithContext(t.Context(), method, "/image/schematic-id/v1.9.0/kernel-amd64", nil)
			request.Header.Set("Range", "bytes=2-3")

			response := httptest.NewRecorder()

			require.NoError(t, handler.Serve(t.Context(), response, request, nil))
			require.Equal(t, http.StatusOK, response.Code)
			require.Equal(t, "5", response.Header().Get("Content-Length"))
			require.Empty(t, response.Header().Get("Accept-Ranges"),
				"ranges are not advertised for an asset which cannot be read from any offset")

			if method == http.MethodGet {
				require.Equal(t, "asset", response.Body.String())
			}
		})
	}
}

func TestImageHandlerFailsBeforeSuccessWhenRangeReaderFails(t *testing.T) {
	t.Parallel()

	readerErr := errors.New("reader unavailable")

	handler := newRangedImageHandler(&rangedImageAsset{content: "asset", openErr: readerErr})
	writer := &statusTrackingWriter{header: http.Header{}}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/id/v1/kernel-amd64", nil)

	require.ErrorIs(t, handler.Serve(t.Context(), writer, request, nil), readerErr)
	require.Zero(t, writer.status)
}

func TestImageHandlerReportsReaderErrorOfRangedAsset(t *testing.T) {
	t.Parallel()

	readErr := errors.New("object storage is unavailable")

	for _, test := range []struct {
		headers    map[string]string
		name       string
		wantStatus int
	}{
		{
			name:       "whole asset",
			wantStatus: http.StatusOK,
		},
		{
			name:       "range",
			headers:    map[string]string{"Range": "bytes=2-5"},
			wantStatus: http.StatusPartialContent,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ranged := &rangedImageAsset{content: "asset-bytes", readErr: readErr}

			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/image/schematic-id/v1.9.0/kernel-amd64", nil)
			for name, value := range test.headers {
				request.Header.Set(name, value)
			}

			response := httptest.NewRecorder()

			// The status is on the wire already when the storage fails, so the error can only be reported.
			require.ErrorIs(t, newRangedImageHandler(ranged).Serve(t.Context(), response, request, nil), readErr)
			require.Equal(t, test.wantStatus, response.Code)
			require.Equal(t, 1, ranged.closed)
		})
	}
}
