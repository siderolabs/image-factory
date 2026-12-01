// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package profile implements handling of Talos profiles.
package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/siderolabs/gen/value"
	"github.com/siderolabs/gen/xerrors"
	"github.com/siderolabs/gen/xslices"
	"github.com/siderolabs/talos/pkg/imager/profile"
	"github.com/siderolabs/talos/pkg/machinery/config/merge"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/imager/quirks"
	"github.com/siderolabs/talos/pkg/machinery/meta"
	"go.yaml.in/yaml/v4"

	"github.com/siderolabs/image-factory/internal/artifacts"
	"github.com/siderolabs/image-factory/internal/secureboot"
	ifconstants "github.com/siderolabs/image-factory/pkg/constants"
	schematicpkg "github.com/siderolabs/image-factory/pkg/schematic"
)

// InvalidErrorTag tags errors related to invalid profiles.
type InvalidErrorTag struct{}

// parsePlatformArch parses platform-arch string into the profile.
//
// Supported formats:
// - metal-amd64
// - aws-arm64-secureboot.
func parsePlatformArch(s string, prof *profile.Profile) error {
	s, ok := strings.CutSuffix(s, "-secureboot")
	if ok {
		prof.SecureBoot = new(true)
	}

	platform, rest, ok := strings.Cut(s, "-")
	if !ok {
		return xerrors.NewTaggedf[InvalidErrorTag]("invalid platform-arch: %q", s)
	}

	// special case for 'digital-ocean' platform which has a dash in it
	if platform == "digital" && strings.HasPrefix(rest, "ocean-") {
		platform = "digital-ocean"
		rest = strings.TrimPrefix(rest, "ocean-")
	}

	prof.Platform = platform

	return parseArch(rest, prof)
}

func parseArch(s string, prof *profile.Profile) error {
	switch artifacts.Arch(s) {
	case artifacts.ArchAmd64, artifacts.ArchArm64:
		prof.Arch = s
	case "x86_64", "i386":
		// handle iPXE-specific arch names (https://ipxe.org/cfg/buildarch)
		prof.Arch = string(artifacts.ArchAmd64)
	default:
		return xerrors.NewTaggedf[InvalidErrorTag]("invalid architecture: %q", s)
	}

	return nil
}

// ParseFromPath parses imager profile from the file path.
//
//nolint:gocognit,gocyclo,cyclop
func ParseFromPath(path, version string) (profile.Profile, error) {
	var prof profile.Profile

	// kernel-<arch>
	if rest, ok := strings.CutPrefix(path, "kernel-"); ok {
		prof.Output.Kind = profile.OutKindKernel
		prof.Output.OutFormat = profile.OutFormatRaw
		prof.Platform = constants.PlatformMetal // doesn't matter for kernel output

		if err := parseArch(rest, &prof); err != nil {
			return prof, err
		}

		return prof, nil
	}

	// cmdline-<platform>-<arch>
	if rest, ok := strings.CutPrefix(path, "cmdline-"); ok {
		prof.Output.Kind = profile.OutKindCmdline
		prof.Output.OutFormat = profile.OutFormatRaw

		if err := parsePlatformArch(rest, &prof); err != nil {
			return prof, err
		}

		return prof, nil
	}

	// initramfs-<arch>.xz
	if rest, ok := strings.CutPrefix(path, "initramfs-"); ok {
		if rest, ok = strings.CutSuffix(rest, ".xz"); ok {
			prof.Output.Kind = profile.OutKindInitramfs
			prof.Output.OutFormat = profile.OutFormatRaw
			prof.Platform = constants.PlatformMetal // doesn't matter for initramfs output

			if err := parseArch(rest, &prof); err != nil {
				return prof, err
			}

			return prof, nil
		}
	}

	// <platform>-<arch>.iso
	if rest, ok := strings.CutSuffix(path, ".iso"); ok {
		prof.Output.Kind = profile.OutKindISO
		prof.Output.OutFormat = profile.OutFormatRaw

		if err := parsePlatformArch(rest, &prof); err != nil {
			return prof, err
		}

		return prof, nil
	}

	// <platform>-<arch>[-secureboot]-uki.efi
	if rest, ok := strings.CutSuffix(path, "-uki.efi"); ok {
		prof.Output.Kind = profile.OutKindUKI
		prof.Output.OutFormat = profile.OutFormatRaw

		if err := parsePlatformArch(rest, &prof); err != nil {
			return prof, err
		}

		return prof, nil
	}

	// installer-<arch>[-secureboot].tar
	if rest, ok := strings.CutPrefix(path, "installer-"); ok {
		if rest, ok = strings.CutSuffix(rest, ".tar"); ok {
			prof.Output.Kind = profile.OutKindInstaller
			prof.Output.OutFormat = profile.OutFormatRaw
			prof.Platform = constants.PlatformMetal // default installer platform

			rest, ok = strings.CutSuffix(rest, "-secureboot")
			if ok {
				prof.SecureBoot = new(true)
			}

			if err := parseArch(rest, &prof); err != nil {
				return prof, err
			}

			return prof, nil
		}
	}

	// <platform>-installer-<arch>[-secureboot].tar
	if platform, rest, ok := strings.Cut(path, "-installer-"); ok {
		if rest, ok = strings.CutSuffix(rest, ".tar"); ok {
			prof.Output.Kind = profile.OutKindInstaller
			prof.Output.OutFormat = profile.OutFormatRaw

			if err := parsePlatformArch(platform+"-"+rest, &prof); err != nil {
				return prof, err
			}

			return prof, nil
		}
	}

	// at this point, we assume that the path is a disk image, so we start parsing it from the end, cutting the output format suffixes
	prof.Output.Kind = profile.OutKindImage
	prof.Output.ImageOptions = &profile.ImageOptions{
		DiskSize: profile.DefaultRAWDiskSize,
	}

	// first, cut output format: .tar.gz, .gz, .xz (otherwise it's raw uncompressed)
	prof.Output.OutFormat = profile.OutFormatRaw

	for _, outFormat := range []profile.OutFormat{
		profile.OutFormatTar,
		profile.OutFormatGZ,
		profile.OutFormatXZ,
		profile.OutFormatZSTD,
	} {
		var ok bool

		if path, ok = strings.CutSuffix(path, outFormat.String()); ok {
			prof.Output.OutFormat = outFormat

			break
		}
	}

	// second, figure out the disk format
	for _, diskFormat := range []profile.DiskFormat{
		profile.DiskFormatRaw,
		profile.DiskFormatQCOW2,
		profile.DiskFormatVPC,
		profile.DiskFormatOVA,
	} {
		var ok bool

		if path, ok = strings.CutSuffix(path, "."+diskFormat.String()); ok {
			prof.Output.ImageOptions.DiskFormat = diskFormat

			if diskFormat == profile.DiskFormatQCOW2 {
				prof.Output.ImageOptions.DiskFormatOptions = "cluster_size=8k"
			}

			break
		}
	}

	if prof.Output.ImageOptions.DiskFormat == profile.DiskFormatUnknown {
		return prof, xerrors.NewTaggedf[InvalidErrorTag]("invalid profile path: %q", path)
	}

	// third, figure out the platform and arch
	if err := parsePlatformArch(path, &prof); err != nil {
		return prof, err
	}

	// last step: pull in the disk format options from the respective default profile (if any)
	if defaultProfile, ok := profile.Default[prof.Platform]; ok {
		if defaultProfile.Output.ImageOptions.DiskSize != 0 {
			prof.Output.ImageOptions.DiskSize = defaultProfile.Output.ImageOptions.DiskSize
		}

		if defaultProfile.Output.ImageOptions.DiskFormatOptions != "" {
			prof.Output.ImageOptions.DiskFormatOptions = defaultProfile.Output.ImageOptions.DiskFormatOptions
		}
	}

	return prof, nil
}

// InstallerProfile returns a profile to be used for installer image.
func InstallerProfile(secureboot bool, arch artifacts.Arch, platform string) profile.Profile {
	var prof profile.Profile

	if platform == "" {
		platform = constants.PlatformMetal
	}

	prof.Output.Kind = profile.OutKindInstaller
	prof.Output.OutFormat = profile.OutFormatRaw
	prof.Arch = string(arch)
	prof.Platform = platform

	if secureboot {
		prof.SecureBoot = new(true)
	}

	return prof
}

// ArtifactProducer is a type which produces a set of extensions/meta information, installer images, etc..
type ArtifactProducer interface {
	GetSchematicExtension(context.Context, string, *schematicpkg.Schematic) (string, error)
	GetOfficialExtensions(context.Context, string) ([]artifacts.ExtensionRef, error)
	GetOfficialOverlays(context.Context, string) ([]artifacts.OverlayRef, error)
	GetExtensionImage(context.Context, artifacts.Arch, artifacts.ExtensionRef) (string, error)
	GetOverlayImage(context.Context, artifacts.Arch, artifacts.OverlayRef) (string, error)
	GetOverlayArtifact(context.Context, artifacts.Arch, artifacts.OverlayRef, artifacts.OverlayKind) (string, error)
	GetInstallerImage(context.Context, artifacts.Arch, string) (string, error)
	GetTalosctlImage(context.Context, string) (string, error)
	InstallerImageName(string) string
}

// DependencyArtifactProducer resolves both the local OCI layout and the exact
// platform manifest consumed from it.
type DependencyArtifactProducer interface {
	ArtifactProducer
	GetInstallerDependency(context.Context, artifacts.Arch, string) (artifacts.ImageDependency, error)
	GetExtensionDependency(context.Context, artifacts.Arch, artifacts.ExtensionRef) (artifacts.ImageDependency, error)
	GetOverlayDependency(context.Context, artifacts.Arch, artifacts.OverlayRef) (artifacts.ImageDependency, error)
}

// EnhancementDependency records an immutable image input selected while
// enhancing a profile.
type EnhancementDependency struct {
	Kind  string
	Arch  artifacts.Arch
	Image artifacts.ImageDependency
}

// EnhancementResult contains the enhanced profile and the image inputs that
// were actually selected to build it.
type EnhancementResult struct {
	Profile      profile.Profile
	Dependencies []EnhancementDependency
}

type dependencyCapturingProducer struct {
	DependencyArtifactProducer

	seen         map[string]struct{}
	dependencies []EnhancementDependency
}

func (producer *dependencyCapturingProducer) capture(kind string, arch artifacts.Arch, dependency artifacts.ImageDependency) string {
	key := fmt.Sprintf("%s|%s|%s", kind, arch, dependency.Ref)
	if _, ok := producer.seen[key]; !ok {
		producer.seen[key] = struct{}{}
		producer.dependencies = append(producer.dependencies, EnhancementDependency{Kind: kind, Arch: arch, Image: dependency})
	}

	return dependency.OCIPath
}

func (producer *dependencyCapturingProducer) GetInstallerImage(ctx context.Context, arch artifacts.Arch, version string) (string, error) {
	dependency, err := producer.GetInstallerDependency(ctx, arch, version)
	if err != nil {
		return "", err
	}

	return producer.capture("base-installer", arch, dependency), nil
}

func (producer *dependencyCapturingProducer) GetExtensionImage(ctx context.Context, arch artifacts.Arch, ref artifacts.ExtensionRef) (string, error) {
	dependency, err := producer.GetExtensionDependency(ctx, arch, ref)
	if err != nil {
		return "", err
	}

	return producer.capture("extension", arch, dependency), nil
}

func (producer *dependencyCapturingProducer) GetOverlayImage(ctx context.Context, arch artifacts.Arch, ref artifacts.OverlayRef) (string, error) {
	dependency, err := producer.GetOverlayDependency(ctx, arch, ref)
	if err != nil {
		return "", err
	}

	return producer.capture("overlay", arch, dependency), nil
}

// EnhanceFromSchematicWithDependencies enhances a profile while retaining the
// immutable image dependencies selected by that exact operation.
func EnhanceFromSchematicWithDependencies(
	ctx context.Context,
	prof profile.Profile,
	schematic *schematicpkg.Schematic,
	artifactProducer DependencyArtifactProducer,
	secureBootService *secureboot.Service,
	versionTag string,
) (EnhancementResult, error) {
	capturingProducer := &dependencyCapturingProducer{
		DependencyArtifactProducer: artifactProducer,
		seen:                       map[string]struct{}{},
	}

	enhancedProfile, err := EnhanceFromSchematic(ctx, prof, schematic, capturingProducer, secureBootService, versionTag)
	if err != nil {
		return EnhancementResult{}, err
	}

	for _, dependency := range capturingProducer.dependencies {
		if dependency.Kind == "base-installer" {
			// Bind the asset cache identity to the immutable base Installer selected above.
			// This intentionally invalidates entries keyed by the former synthetic tag.
			enhancedProfile.Input.BaseInstaller.ImageRef = dependency.Image.Ref.String()

			break
		}
	}

	return EnhancementResult{Profile: enhancedProfile, Dependencies: capturingProducer.dependencies}, nil
}

func findExtension(availableExtensions []artifacts.ExtensionRef, extensionName string) artifacts.ExtensionRef {
	for _, availableExtension := range availableExtensions {
		if availableExtension.TaggedReference.RepositoryStr() == extensionName {
			return availableExtension
		}
	}

	return artifacts.ExtensionRef{}
}

func ExtensionNameAlias(extensionName string) (string, bool) {
	switch extensionName {
	case "siderolabs/v4l-uvc": // wrong name in the extension manifest
		return "siderolabs/v4l-uvc-drivers", true
	case "siderolabs/usb-modem": // wrong name in the extension manifest
		return "siderolabs/usb-modem-drivers", true
	case "siderolabs/gasket": // wrong name in the extension manifest
		return "siderolabs/gasket-driver", true
	case "siderolabs/talos-vmtoolsd": // wrong name in the extension manifest
		return "siderolabs/vmtoolsd-guest-agent", true
	case "siderolabs/xe-guest-utilities": // extension got renamed
		return "siderolabs/xen-guest-agent", true
	case "siderolabs/nvidia-container-toolkit": // extension got renamed
		return "siderolabs/nvidia-container-toolkit-lts", true
	case "siderolabs/nvidia-open-gpu-kernel-modules": // extension got renamed
		return "siderolabs/nvidia-open-gpu-kernel-modules-lts", true
	case "siderolabs/nonfree-kmod-nvidia": // extension got renamed
		return "siderolabs/nonfree-kmod-nvidia-lts", true
	case "siderolabs/nvidia-fabricmanager": // extension got renamed
		return "siderolabs/nvidia-fabric-manager-lts", true
	case "siderolabs/i915-ucode": // extension got renamed
		return "siderolabs/i915", true
	case "siderolabs/amdgpu-firmware": // extension got renamed
		return "siderolabs/amdgpu", true
	case "siderolabs/nonfree-kmod-nvidia-lts":
		return "siderolabs/nvidia-open-gpu-kernel-modules-lts", true // Talos 1.15, the NVIDIA LTS 620.x removed the nonfree- version
	default:
		return "", false
	}
}

// EnhanceFromSchematic enhances the profile with the schematic.
//
//nolint:gocognit,gocyclo,cyclop,maintidx
func EnhanceFromSchematic(
	ctx context.Context,
	prof profile.Profile,
	schematic *schematicpkg.Schematic,
	artifactProducer ArtifactProducer,
	secureBootService *secureboot.Service,
	versionTag string,
) (profile.Profile, error) {
	metricsOnce.Do(initMetrics)

	if prof.Output.Kind != profile.OutKindCmdline && prof.Output.Kind != profile.OutKindKernel {
		if schematic.Customization.EmbeddedMachineConfiguration != "" {
			if !quirks.New(versionTag).SupportsEmbeddedConfig() {
				return prof, xerrors.NewTaggedf[InvalidErrorTag]("embedding configuration is not supported for Talos version %s", versionTag)
			}

			prof.Customization.EmbeddedMachineConfiguration = schematic.Customization.EmbeddedMachineConfiguration
		}
	}

	if shouldAutoSignInstaller(prof, secureBootService, versionTag) {
		if _, err := secureBootService.GetSecureBootAssets(); err == nil {
			prof.SecureBoot = new(true)
		} else if !errors.Is(err, secureboot.ErrDisabled) {
			return prof, err
		}
	}

	if prof.SecureBootEnabled() {
		secureBootAssets, err := secureBootService.GetSecureBootAssets()
		if err != nil {
			if errors.Is(err, secureboot.ErrDisabled) {
				return prof, xerrors.NewTagged[InvalidErrorTag](err)
			}

			return prof, err
		}

		secureBootAssetsCopy := secureBootAssets.DeepCopy()

		if schematic.Customization.SecureBoot.IncludeWellKnownCertificates {
			secureBootAssetsCopy.IncludeWellKnownCerts = true
		}

		prof.Input.SecureBoot = &secureBootAssetsCopy

		if enroll := schematic.Customization.SecureBoot.EnrollKeys; enroll != "" {
			enrollKeys, err := profile.SDBootEnrollKeysString(enroll)
			if err != nil {
				return prof, xerrors.NewTaggedf[InvalidErrorTag]("invalid secureboot enrollKeys value %q: %w", enroll, err)
			}

			// secure-boot-enroll only applies to the ESP loader.conf, i.e. the ISO and
			// disk image outputs; it is meaningless for installer/UKI outputs.
			switch prof.Output.Kind { //nolint:exhaustive
			case profile.OutKindISO:
				if prof.Output.ISOOptions == nil {
					prof.Output.ISOOptions = &profile.ISOOptions{}
				}

				prof.Output.ISOOptions.SDBootEnrollKeys = enrollKeys
			case profile.OutKindImage:
				if prof.Output.ImageOptions == nil {
					prof.Output.ImageOptions = &profile.ImageOptions{}
				}

				prof.Output.ImageOptions.SDBootEnrollKeys = enrollKeys
			}
		}
	}

	if schematic.Overlay.Name != "" && !quirks.New(versionTag).SupportsOverlay() {
		return prof, xerrors.NewTaggedf[InvalidErrorTag]("overlay is not supported for Talos version %s", versionTag)
	}

	if prof.Output.Kind == profile.OutKindInstaller {
		if installerImagePath, err := artifactProducer.GetInstallerImage(ctx, artifacts.Arch(prof.Arch), versionTag); err == nil {
			prof.Input.BaseInstaller.ImageRef = artifactProducer.InstallerImageName(versionTag) + ":" + versionTag // fake reference
			prof.Input.BaseInstaller.OCIPath = installerImagePath
		} else {
			return prof, fmt.Errorf("failed to get base installer: %w", err)
		}
	}

	if prof.Output.Kind != profile.OutKindCmdline && prof.Output.Kind != profile.OutKindKernel {
		if len(schematic.Customization.SystemExtensions.OfficialExtensions) > 0 {
			availableExtensions, err := artifactProducer.GetOfficialExtensions(ctx, versionTag)
			if err != nil {
				return prof, fmt.Errorf("error getting official extensions: %w", err)
			}

			seenExtensions := map[string]struct{}{}

			for _, extensionName := range schematic.Customization.SystemExtensions.OfficialExtensions {
				extensionRef := findExtension(availableExtensions, extensionName)

				if value.IsZero(extensionRef) {
					// try with aliases if not found
					if aliasedName, ok := ExtensionNameAlias(extensionName); ok {
						extensionRef = findExtension(availableExtensions, aliasedName)
					}
				}

				if value.IsZero(extensionRef) {
					return prof, xerrors.NewTaggedf[InvalidErrorTag]("official extension %q is not available for Talos version %s", extensionName, versionTag)
				}

				// Duplicates are rejected on schematic creation, but the schematic might have been
				// stored before that, and an alias resolves to the same extension as its real name.
				if _, seen := seenExtensions[extensionRef.TaggedReference.String()]; seen {
					continue
				}

				seenExtensions[extensionRef.TaggedReference.String()] = struct{}{}

				imagePath, err := artifactProducer.GetExtensionImage(ctx, artifacts.Arch(prof.Arch), extensionRef)
				if err != nil {
					return prof, fmt.Errorf("error getting extension image %s: %w", extensionRef.TaggedReference, err)
				}

				metricSystemExtensionHit.WithLabelValues(extensionName).Inc()

				prof.Input.SystemExtensions = append(prof.Input.SystemExtensions, profile.ContainerAsset{OCIPath: imagePath})
			}
		}

		// append schematic extension
		schematicExtensionPath, err := artifactProducer.GetSchematicExtension(ctx, versionTag, schematic)
		if err != nil {
			return prof, err
		}

		prof.Input.SystemExtensions = append(prof.Input.SystemExtensions, profile.ContainerAsset{TarballPath: schematicExtensionPath})

		if schematic.Overlay.Name != "" {
			availableOverlays, err := artifactProducer.GetOfficialOverlays(ctx, versionTag)
			if err != nil {
				return prof, fmt.Errorf("error getting official overlays: %w", err)
			}

			var overlayRef artifacts.OverlayRef

			for _, availableOverlay := range availableOverlays {
				if availableOverlay.Name == schematic.Overlay.Name {
					overlayRef = availableOverlay

					break
				}
			}

			if value.IsZero(overlayRef) {
				return prof, xerrors.NewTaggedf[InvalidErrorTag]("official overlay %q is not available for Talos version %s", schematic.Overlay.Name, versionTag)
			}

			imageNativePath, err := artifactProducer.GetOverlayImage(ctx, artifacts.Arch(runtime.GOARCH), overlayRef)
			if err != nil {
				return prof, fmt.Errorf("error getting extension image %s: %w", overlayRef.TaggedReference, err)
			}

			imageTargetPath, err := artifactProducer.GetOverlayImage(ctx, artifacts.Arch(prof.Arch), overlayRef)
			if err != nil {
				return prof, fmt.Errorf("error getting extension image %s: %w", overlayRef.TaggedReference, err)
			}

			if err := MergeOverlayProfile(ctx, artifactProducer, &prof, overlayRef); err != nil {
				return prof, fmt.Errorf("error merging overlay profile: %w", err)
			}

			metricSystemExtensionHit.WithLabelValues(schematic.Overlay.Name).Inc()

			prof.Overlay = &profile.OverlayOptions{
				Name:         schematic.Overlay.Name,
				Image:        profile.ContainerAsset{OCIPath: imageNativePath},
				ExtraOptions: schematic.Overlay.Options,
			}

			prof.Input.OverlayInstaller = profile.ContainerAsset{OCIPath: imageTargetPath}
		}
	}

	// skip customizations for profile kinds which don't support it
	// UKI installer has kernel args embedded in the UKI image
	switch prof.Output.Kind { //nolint:exhaustive
	// skip customizations for initramfs/kernel completely since it cannot support extra kernel args & META
	case profile.OutKindInitramfs, profile.OutKindKernel:
	// installer and UKI support extra kernel args if either secure boot is enabled or the version supports unified installer
	case profile.OutKindInstaller, profile.OutKindUKI:
		if prof.SecureBootEnabled() || quirks.New(versionTag).SupportsUnifiedInstaller() {
			prof.Customization.ExtraKernelArgs = append(prof.Customization.ExtraKernelArgs, schematic.Customization.ExtraKernelArgs...)
		}
	case profile.OutKindISO:
		// ISO images support cmdline & META
		setKernelArgsAndMeta(&prof, schematic)

		if schematic.Customization.Bootloader != profile.BootLoaderKindNone {
			if prof.Output.ISOOptions == nil {
				prof.Output.ISOOptions = &profile.ISOOptions{}
			}

			prof.Output.ISOOptions.Bootloader = schematic.Customization.Bootloader
		}
	case profile.OutKindImage:
		// disk images support cmdline & META
		setKernelArgsAndMeta(&prof, schematic)

		if schematic.Customization.Bootloader != profile.BootLoaderKindNone {
			if prof.Output.ImageOptions == nil {
				prof.Output.ImageOptions = &profile.ImageOptions{}
			}

			prof.Output.ImageOptions.Bootloader = schematic.Customization.Bootloader
		}

		if schematic.Customization.DiskImage.SectorSize != 0 {
			// schematics are validated on creation, but re-check here, as the schematic
			// might have been stored before the validation was introduced.
			if sectorSize := schematic.Customization.DiskImage.SectorSize; sectorSize != 512 && sectorSize != 4096 {
				return prof, xerrors.NewTaggedf[InvalidErrorTag]("invalid diskImage sectorSize %d: must be 512 or 4096", sectorSize)
			}

			if prof.Output.ImageOptions == nil {
				prof.Output.ImageOptions = &profile.ImageOptions{}
			}

			prof.Output.ImageOptions.DiskSectorSize = schematic.Customization.DiskImage.SectorSize
		}
	// all other output supports cmdline & META
	default:
		setKernelArgsAndMeta(&prof, schematic)
	}

	prof.Version = versionTag
	prof.Name = ifconstants.TalosName

	return prof, nil
}

func setKernelArgsAndMeta(prof *profile.Profile, schematic *schematicpkg.Schematic) {
	prof.Customization.ExtraKernelArgs = append(prof.Customization.ExtraKernelArgs, schematic.Customization.ExtraKernelArgs...)

	prof.Customization.MetaContents = append(
		prof.Customization.MetaContents,
		xslices.Map(
			schematic.Customization.Meta,
			func(mv schematicpkg.MetaValue) meta.Value {
				return meta.Value{
					Key:   mv.Key,
					Value: mv.Value,
				}
			},
		)...,
	)
}

func shouldAutoSignInstaller(
	prof profile.Profile,
	secureBootService *secureboot.Service,
	versionTag string,
) bool {
	q := quirks.New(versionTag)

	return !prof.SecureBootEnabled() &&
		prof.Output.Kind == profile.OutKindInstaller &&
		q.SupportsUnifiedInstaller() &&
		!q.ForcesLockdownConfidentiality() &&
		secureBootService != nil
}

// MergeOverlayProfile merges the overlay profile into the main profile.
//
// Only some fields from the overlay profile are merged into the main profile.
func MergeOverlayProfile(
	ctx context.Context,
	artifactProducer ArtifactProducer,
	prof *profile.Profile,
	overlayRef artifacts.OverlayRef,
) error {
	overlayProfilePath, err := artifactProducer.GetOverlayArtifact(ctx, artifacts.Arch(prof.Arch), overlayRef, artifacts.OverlayKindProfiles)
	if err != nil {
		return fmt.Errorf("error getting overlay profiles %s: %w", overlayRef.TaggedReference, err)
	}

	var overlayProfile profile.Profile

	overlayProfileData, err := os.ReadFile(filepath.Join(overlayProfilePath, overlayRef.Name+".yaml"))
	if err != nil {
		return fmt.Errorf("error reading overlay profile %s: %w", overlayProfilePath, err)
	}

	if err = yaml.Unmarshal(overlayProfileData, &overlayProfile); err != nil {
		return fmt.Errorf("error unmarshalling overlay profile %s: %w", overlayProfilePath, err)
	}

	// zero out fields in the overlay profile which are set explicitly by the Image Factory
	overlayProfile.Input = profile.Input{}
	overlayProfile.Arch = ""
	overlayProfile.Platform = ""
	overlayProfile.Overlay = nil
	overlayProfile.Version = ""
	overlayProfile.SecureBoot = nil
	overlayProfile.Output.Kind = profile.OutputKind(0)
	overlayProfile.Output.OutFormat = profile.OutFormat(0)

	if overlayProfile.Output.ImageOptions != nil {
		overlayProfile.Output.ImageOptions.DiskFormat = profile.DiskFormat(0)
		overlayProfile.Output.ImageOptions.DiskFormatOptions = ""
		overlayProfile.Output.ImageOptions.DiskSize = 0
	}

	if err = merge.Merge(prof, &overlayProfile); err != nil {
		return fmt.Errorf("error merging overlay profile %s: %w", overlayProfilePath, err)
	}

	return nil
}

var (
	metricSystemExtensionHit *prometheus.CounterVec
	metricsOnce              sync.Once
)

func initMetrics() {
	metricSystemExtensionHit = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "image_factory_profile_system_extension_hits_total",
			Help: "Number of times system extension was used in images build.",
		},
		[]string{"extension"},
	)

	prometheus.MustRegister(metricSystemExtensionHit)
}
