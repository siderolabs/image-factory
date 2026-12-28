// Copyright (c) 2026 Sidero Labs, Inc.
//
// Use of this software is governed by the Business Source License
// included in the LICENSE file.

//go:build enterprise

package tokens

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"golang.org/x/sync/errgroup"

	"github.com/siderolabs/image-factory/internal/apitoken"
	"github.com/siderolabs/image-factory/internal/regtransport"
	"github.com/siderolabs/image-factory/internal/remotewrap"
)

// RecordMediaType is the media type for an API token record stored in the OCI registry.
const RecordMediaType types.MediaType = "application/vnd.sidero.dev-image.api-token-record+json"

// recordManifestAnnotation embeds the JSON record directly in the OCI image manifest so Valid and
// List resolve in a single manifest GET without fetching the layer blob (nor following CDN redirects),
// while retaining the layer for backward compatibility with older readers and records.
const recordManifestAnnotation = "dev.sidero.image-factory/api-token-record"

// maxConcurrentRecordReads bounds parallel registry reads during token listing.
const maxConcurrentRecordReads = 16

// ErrNotFound is returned when a token ID isn't present in an org's records.
var ErrNotFound = errors.New("tokens: token not found")

// Record describes a stored token.
type Record struct {
	CreatedAt      time.Time        `json:"created_at"`
	ExpiresAt      time.Time        `json:"expires_at"`
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Scopes         []apitoken.Scope `json:"scopes"`
	IssuableScopes []apitoken.Scope `json:"issuable_scopes,omitempty"`
}

// storedRecord is the immutable token record or its revocation tombstone stored under a
// token-specific OCI tag.
type storedRecord struct {
	OrgID   string `json:"org_id"`
	Record  Record `json:"record"`
	Revoked bool   `json:"revoked"`
}

// Storage is a registry-backed set of stored tokens.
//
// Each org gets its own repository under the configured base, and each of its tokens is one tag
// in it named for the token's jti. This avoids lost updates between factory replicas:
// independent creates never write the same mutable tag, while revocation replaces only that
// token's tag with a tombstone. Verification reads that exact tag, so it costs one registry read
// and observes writes from every replica, and a listing is bounded by one org's token count
// rather than by every token in the deployment.
//
// The org ID is hashed into the repository path rather than used directly: an htpasswd username
// may contain characters an OCI path component may not.
type Storage struct {
	pusher     remotewrap.Pusher
	puller     remotewrap.Puller
	repository name.Repository
	remoteOpts []remote.Option
}

// NewStorage creates registry-backed token storage, mirroring the schematic/SPDX registry
// storage constructors: it builds its own pusher/puller from the repository and remote options.
func NewStorage(repository name.Repository, refreshInterval time.Duration, remoteOpts []remote.Option) (*Storage, error) {
	pusher, err := remotewrap.NewPusher(refreshInterval, nil, remoteOpts)
	if err != nil {
		return nil, fmt.Errorf("tokens: failed to create pusher: %w", err)
	}

	puller, err := remotewrap.NewPuller(refreshInterval, nil, remoteOpts)
	if err != nil {
		return nil, fmt.Errorf("tokens: failed to create puller: %w", err)
	}

	return &Storage{
		pusher:     pusher,
		puller:     puller,
		repository: repository,
		remoteOpts: slices.Clone(remoteOpts),
	}, nil
}

// List returns the currently active tokens for an org, always reading through to the registry
// so create/list/revoke round-trips in the UI see their own writes immediately.
func (s *Storage) List(ctx context.Context, orgID string) ([]Record, error) {
	tokens, err := s.readRecords(ctx, orgID)
	if err != nil {
		return nil, err
	}

	return tokens, nil
}

// Create stores a new token record under a token-specific tag.
func (s *Storage) Create(ctx context.Context, orgID string, record Record) error {
	if err := s.pushRecord(ctx, orgID, record, false); err != nil {
		return err
	}

	return nil
}

// Revoke replaces id's record with a tombstone. Returns ErrNotFound if id isn't active.
func (s *Storage) Revoke(ctx context.Context, orgID, id string) error {
	stored, err := s.readRecord(ctx, s.orgRepository(orgID).Tag(id))
	if err != nil {
		if regtransport.IsNotFound(err) {
			return ErrNotFound
		}

		return fmt.Errorf("tokens: failed to read token %q for org %q: %w", id, orgID, err)
	}

	if stored.OrgID != orgID || stored.Record.ID != id || stored.Revoked {
		return ErrNotFound
	}

	if err := s.pushRecord(ctx, orgID, stored.Record, true); err != nil {
		return err
	}

	return nil
}

// Valid reports whether jti is currently a live (non-revoked and unexpired) token for orgID.
// The deterministic tag makes this one registry read rather than a repository listing.
func (s *Storage) Valid(ctx context.Context, orgID, jti string) (bool, error) {
	stored, err := s.readRecord(ctx, s.orgRepository(orgID).Tag(jti))
	if err != nil {
		// with the factory's credentials, a missing repository or tag is a 404, a 403 means the read failed
		if regtransport.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("tokens: failed to read token %q for org %q: %w", jti, orgID, err)
	}

	return stored.OrgID == orgID &&
		stored.Record.ID == jti &&
		!stored.Revoked &&
		stored.Record.ExpiresAt.After(time.Now()), nil
}

func (s *Storage) readRecords(ctx context.Context, orgID string) ([]Record, error) {
	options := append(slices.Clone(s.remoteOpts), remote.WithContext(ctx))
	repository := s.orgRepository(orgID)

	tags, err := remote.List(repository, options...)
	if err != nil {
		if regtransport.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("tokens: failed to list records for org %q: %w", orgID, err)
	}

	storedRecords := make([]storedRecord, len(tags))

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(maxConcurrentRecordReads)

	for i, tag := range tags {
		g.Go(func() error {
			stored, readErr := s.readRecord(gctx, repository.Tag(tag))
			if readErr != nil {
				return fmt.Errorf("tokens: failed to read record tag %q for org %q: %w", tag, orgID, readErr)
			}

			storedRecords[i] = stored

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	now := time.Now()
	tokens := make([]Record, 0, len(tags))

	for _, stored := range storedRecords {
		// Verify the embedded org ID as well as the hashed repository path so even a
		// theoretical hash collision cannot expose another organization's record.
		if stored.OrgID != orgID || stored.Revoked || !stored.Record.ExpiresAt.After(now) {
			continue
		}

		tokens = append(tokens, stored.Record)
	}

	slices.SortFunc(tokens, func(a, b Record) int {
		if result := a.CreatedAt.Compare(b.CreatedAt); result != 0 {
			return result
		}

		return cmp.Compare(a.ID, b.ID)
	})

	return tokens, nil
}

func (s *Storage) readRecord(ctx context.Context, ref name.Tag) (storedRecord, error) {
	desc, err := s.puller.Get(ctx, ref)
	if err != nil {
		return storedRecord{}, err
	}

	img, err := desc.Image()
	if err != nil {
		return storedRecord{}, fmt.Errorf("failed to read record image: %w", err)
	}

	if manifest, manifestErr := img.Manifest(); manifestErr == nil {
		if raw, ok := manifest.Annotations[recordManifestAnnotation]; ok {
			var stored storedRecord
			if err := json.Unmarshal([]byte(raw), &stored); err != nil {
				return storedRecord{}, fmt.Errorf("failed to parse manifest record annotation: %w", err)
			}

			return stored, nil
		}
	}

	layers, err := img.Layers()
	if err != nil {
		return storedRecord{}, fmt.Errorf("failed to read record layers: %w", err)
	}

	if len(layers) != 1 {
		return storedRecord{}, fmt.Errorf("unexpected record layer count %d", len(layers))
	}

	r, err := layers[0].Compressed()
	if err != nil {
		return storedRecord{}, fmt.Errorf("failed to read record layer: %w", err)
	}

	defer r.Close() //nolint:errcheck

	data, err := io.ReadAll(r)
	if err != nil {
		return storedRecord{}, fmt.Errorf("failed to read record data: %w", err)
	}

	var stored storedRecord

	if err := json.Unmarshal(data, &stored); err != nil {
		return storedRecord{}, fmt.Errorf("failed to parse record: %w", err)
	}

	return stored, nil
}

func (s *Storage) pushRecord(ctx context.Context, orgID string, record Record, revoked bool) error {
	data, err := json.Marshal(storedRecord{OrgID: orgID, Record: record, Revoked: revoked})
	if err != nil {
		return fmt.Errorf("tokens: failed to marshal token %q for org %q: %w", record.ID, orgID, err)
	}

	layer, err := partial.CompressedToLayer(&layerWrapper{content: data})
	if err != nil {
		return fmt.Errorf("tokens: failed to create token %q layer for org %q: %w", record.ID, orgID, err)
	}

	base := mutate.MediaType(empty.Image, types.OCIManifestSchema1)

	img, err := mutate.AppendLayers(base, layer)
	if err != nil {
		return fmt.Errorf("tokens: failed to append token %q layer for org %q: %w", record.ID, orgID, err)
	}

	annotated, ok := mutate.Annotations(img, map[string]string{
		recordManifestAnnotation: string(data),
	}).(v1.Image)
	if !ok {
		return fmt.Errorf("tokens: failed to annotate token %q image for org %q", record.ID, orgID)
	}

	if err := s.pusher.Push(ctx, s.orgRepository(orgID).Tag(record.ID), annotated); err != nil {
		return fmt.Errorf("tokens: failed to push token %q for org %q: %w", record.ID, orgID, err)
	}

	return nil
}

// orgRepository returns the repository holding orgID's token records, one tag per token.
//
// Registry.Repo carries the base repository's registry across, so a repository parsed as
// insecure stays insecure.
func (s *Storage) orgRepository(orgID string) name.Repository {
	return s.repository.Repo(s.repository.RepositoryStr(), orgPathComponent(orgID))
}

func orgPathComponent(orgID string) string {
	orgHash := sha256.Sum256([]byte(orgID))

	// Half a SHA-256 digest keeps the path compact while retaining 128 bits of collision
	// resistance; the embedded org ID is also checked when records are read.
	return hex.EncodeToString(orgHash[:len(orgHash)/2])
}

// layerWrapper adapts raw JSON content to the v1.Layer interface expected by the OCI push path.
type layerWrapper struct {
	content []byte
}

// Digest returns the hash of the compressed layer.
func (w *layerWrapper) Digest() (v1.Hash, error) {
	hash, _, err := v1.SHA256(bytes.NewReader(w.content))

	return hash, err
}

// Compressed returns an io.ReadCloser for the compressed layer contents.
func (w *layerWrapper) Compressed() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(w.content)), nil
}

// Size returns the compressed size of the layer.
func (w *layerWrapper) Size() (int64, error) {
	return int64(len(w.content)), nil
}

// MediaType returns the media type for the layer.
func (w *layerWrapper) MediaType() (types.MediaType, error) {
	return RecordMediaType, nil
}
