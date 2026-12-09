// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package secureboot

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	sideroX509 "github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/talos/pkg/imager/profile"
	"github.com/siderolabs/talos/pkg/machinery/api/signer"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// keySigner signs digests with an RSA key.
type keySigner interface {
	Public() *rsa.PublicKey
	Sign(ctx context.Context, digest []byte, opts crypto.SignerOpts) ([]byte, error)
}

// memorySigner is a keySigner for an RSA key held in memory.
type memorySigner struct {
	key *rsa.PrivateKey
}

func (s memorySigner) Public() *rsa.PublicKey {
	return &s.key.PublicKey
}

func (s memorySigner) Sign(_ context.Context, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	return s.key.Sign(rand.Reader, digest, opts)
}

// signerServer serves an RSA key over the Talos SignerService API.
type signerServer struct {
	signer.UnimplementedSignerServiceServer

	logger *zap.Logger
	key    keySigner
	cert   *x509.Certificate
}

func (s *signerServer) GetCertificate(context.Context, *emptypb.Empty) (*signer.CertificateResponse, error) {
	if s.cert == nil {
		return nil, status.Error(codes.NotFound, "signer has no certificate")
	}

	return &signer.CertificateResponse{
		CertPem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.cert.Raw}),
	}, nil
}

func (s *signerServer) GetPublicKey(context.Context, *emptypb.Empty) (*signer.PublicKeyResponse, error) {
	der, err := x509.MarshalPKIXPublicKey(s.key.Public())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "marshal public key: %v", err)
	}

	return &signer.PublicKeyResponse{
		PubKeyPem: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
	}, nil
}

func (s *signerServer) Sign(ctx context.Context, req *signer.SignRequest) (*signer.SignResponse, error) {
	var hash crypto.Hash

	switch req.GetHash() {
	case signer.Hash_HASH_SHA256:
		hash = crypto.SHA256
	case signer.Hash_HASH_SHA384:
		hash = crypto.SHA384
	case signer.Hash_HASH_SHA512:
		hash = crypto.SHA512
	case signer.Hash_HASH_UNSPECIFIED:
		fallthrough
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unsupported hash %s", req.GetHash())
	}

	var opts crypto.SignerOpts

	switch req.GetScheme() {
	case signer.Scheme_SCHEME_RSA_PKCS1V15:
		opts = hash
	case signer.Scheme_SCHEME_RSA_PSS:
		opts = &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hash}
	case signer.Scheme_SCHEME_UNSPECIFIED:
		fallthrough
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unsupported scheme %s", req.GetScheme())
	}

	signature, err := s.key.Sign(ctx, req.GetDigest(), opts)
	if err != nil {
		s.logger.Warn("signing failed", zap.String("hash", req.GetHash().String()), zap.String("scheme", req.GetScheme().String()), zap.Error(err))

		return nil, status.Errorf(codes.Internal, "sign: %v", err)
	}

	return &signer.SignResponse{Signature: signature}, nil
}

// newSignerService serves the two keys on the imager's signer sockets and returns the SecureBoot service using them.
//
// The PEM certificate at signingCertPath has to belong to signingKey.
func newSignerService(ctx context.Context, logger *zap.Logger, signingKey, pcrKey keySigner, signingCertPath string) (*Service, error) {
	certPEM, err := os.ReadFile(signingCertPath)
	if err != nil {
		return nil, err
	}

	cert, err := (&sideroX509.PEMEncodedCertificate{Crt: certPEM}).GetCert()
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", signingCertPath, err)
	}

	if certKey, ok := cert.PublicKey.(*rsa.PublicKey); !ok || !certKey.Equal(signingKey.Public()) {
		return nil, fmt.Errorf("%s does not match the signing key", signingCertPath)
	}

	secureBootAddr, err := serveSigner(ctx, "secureboot", &signerServer{
		logger: logger.With(zap.String("signer", "secureboot")),
		key:    signingKey,
		cert:   cert,
	})
	if err != nil {
		return nil, err
	}

	pcrAddr, err := serveSigner(ctx, "pcr", &signerServer{
		logger: logger.With(zap.String("signer", "pcr")),
		key:    pcrKey,
	})
	if err != nil {
		return nil, err
	}

	logger.Info("SecureBoot signers are served to the imager",
		zap.String("secureboot_signer", secureBootAddr),
		zap.String("pcr_signer", pcrAddr),
		zap.String("signing_cert_subject", cert.Subject.String()),
	)

	return &Service{
		in: &profile.SecureBootAssets{
			SecureBootSigner: profile.SigningKeyAndCertificate{SignerAddress: secureBootAddr},
			PCRSigner:        profile.SigningKey{SignerAddress: pcrAddr},
		},
	}, nil
}

// signerSocketDir is the directory below the temp dir holding the signer sockets.
const signerSocketDir = "image-factory-signer"

// serveSigner serves srv for the lifetime of the process on a unix socket
// below the temp dir and returns the address for the imager profile.
//
// The path is fixed so that it does not change the profile hash between restarts.
func serveSigner(ctx context.Context, name string, srv *signerServer) (string, error) {
	path := filepath.Join(os.TempDir(), signerSocketDir, name+".sock")

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}

	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	lis, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return "", err
	}

	server := grpc.NewServer()
	signer.RegisterSignerServiceServer(server, srv)

	go func() {
		if err := server.Serve(lis); err != nil {
			srv.logger.Error("signer server stopped", zap.Error(err))
		}
	}()

	return "unix://" + path, nil
}
