package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"hearthworks/baremetal/imaging/internal/buildinfo"
)

const (
	CurrentSchemaVersion = 2
	EFIPartTypeGUID      = "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"
	RootImageFilename    = "root.ext4.partclone.zst"
	EFIImageFilename     = "efi.raw.zst"
	GPTBackupFilename    = "gpt-backup.bin"
	ManifestFilename     = "manifest.json"
	ChecksumsFilename    = "SHA256SUMS"
)

var safeSingleNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Manifest is the versioned JSON schema describing a recovery artifact set.
type Manifest struct {
	SchemaVersion int                  `json:"schema_version"`
	CapturedAtUTC string               `json:"captured_at_utc"`
	Stage         string               `json:"stage"`
	ArtifactName  string               `json:"artifact_name"`
	HostLabel     string               `json:"host_label,omitempty"`
	Build         buildinfo.Info       `json:"build"`
	Deployment    DeploymentProvenance `json:"deployment"`
	RecoveryEnv   RecoveryEnvironment  `json:"recovery_environment"`
	Tools         ToolVersions         `json:"tools"`
	Source        SourceInfo           `json:"source"`
	Destination   DestinationRecord    `json:"destination"`
	Artifacts     ArtifactsInfo        `json:"artifacts"`
	ChecksumsFile string               `json:"checksums_file"`
}

type DeploymentProvenance struct {
	DeploymentCommit string `json:"deployment_commit,omitempty"`
	InstallerID      string `json:"installer_id,omitempty"`
}

type RecoveryEnvironment struct {
	OSPrettyName  string `json:"os_pretty_name,omitempty"`
	KernelRelease string `json:"kernel_release,omitempty"`
}

type ToolVersions struct {
	PartcloneExt4   string `json:"partclone_ext4"`
	PartcloneChkimg string `json:"partclone_chkimg"`
	Zstd            string `json:"zstd"`
	Sgdisk          string `json:"sgdisk"`
	Sfdisk          string `json:"sfdisk"`
	Lsblk           string `json:"lsblk"`
	Blkid           string `json:"blkid"`
	Findmnt         string `json:"findmnt"`
	Swapon          string `json:"swapon"`
}

type SourceInfo struct {
	Disk                         DiskRecord               `json:"disk"`
	RootPartition                PartitionRecord          `json:"root_partition"`
	EFIPartition                 PartitionRecord          `json:"efi_partition"`
	ProtectedPersistentPartition ProtectedPartitionRecord `json:"protected_persistent_partition"`
}

type DiskRecord struct {
	StablePath              string `json:"stable_path"`
	ResolvedPath            string `json:"resolved_path"`
	KName                   string `json:"kname"`
	Major                   uint32 `json:"major"`
	Minor                   uint32 `json:"minor"`
	SizeBytes               uint64 `json:"size_bytes"`
	LogicalSectorSizeBytes  uint64 `json:"logical_sector_size_bytes"`
	PhysicalSectorSizeBytes uint64 `json:"physical_sector_size_bytes"`
	Model                   string `json:"model,omitempty"`
	Serial                  string `json:"serial,omitempty"`
	WWN                     string `json:"wwn,omitempty"`
	PTType                  string `json:"pttype"`
	PTUUID                  string `json:"ptuuid,omitempty"`
}

type PartitionRecord struct {
	StablePath      string `json:"stable_path"`
	ResolvedPath    string `json:"resolved_path"`
	KName           string `json:"kname"`
	ParentKName     string `json:"parent_kname"`
	Major           uint32 `json:"major"`
	Minor           uint32 `json:"minor"`
	SizeBytes       uint64 `json:"size_bytes"`
	StartSector     uint64 `json:"start_sector"`
	SectorSizeBytes uint64 `json:"sector_size_bytes"`
	FSType          string `json:"fstype,omitempty"`
	UUID            string `json:"uuid,omitempty"`
	Label           string `json:"label,omitempty"`
	PartUUID        string `json:"partuuid"`
	PartLabel       string `json:"partlabel,omitempty"`
	PartType        string `json:"parttype,omitempty"`
}

type ProtectedPartitionRecord struct {
	PartitionRecord
	Imaged bool `json:"imaged"`
}

type DestinationRecord struct {
	MountTarget              string `json:"mount_target"`
	MountSource              string `json:"mount_source"`
	FSType                   string `json:"fstype"`
	BlockAncestryInspectable bool   `json:"block_ancestry_inspectable"`
}

type ArtifactsInfo struct {
	RootImage     RootImageRecord     `json:"root_image"`
	EFIImage      EFIImageRecord      `json:"efi_image"`
	GPTBackup     GPTBackupRecord     `json:"gpt_backup"`
	MetadataFiles []string            `json:"metadata_files"`
	ExternalFiles ExternalFilesRecord `json:"external_files"`
}

type RootImageRecord struct {
	Path                string `json:"path"`
	Format              string `json:"format"`
	ZstdLevel           int    `json:"zstd_level"`
	CompressedSizeBytes uint64 `json:"compressed_size_bytes"`
}

type EFIImageRecord struct {
	Path                          string `json:"path"`
	Format                        string `json:"format"`
	ZstdLevel                     int    `json:"zstd_level"`
	CompressedSizeBytes           uint64 `json:"compressed_size_bytes"`
	ExpectedUncompressedSizeBytes uint64 `json:"expected_uncompressed_size_bytes"`
}

type GPTBackupRecord struct {
	Path                 string `json:"path"`
	SizeBytes            uint64 `json:"size_bytes"`
	DisasterRecoveryOnly bool   `json:"disaster_recovery_only"`
}

type ExternalFilesRecord struct {
	PackageManifest   string `json:"package_manifest,omitempty"`
	InventoryMetadata string `json:"inventory_metadata,omitempty"`
}

// ValidateSafeName validates a single safe path component (artifact name or host label).
func ValidateSafeName(label, name string) error {
	if name == "" || name == "." || name == ".." || !safeSingleNameRe.MatchString(name) {
		return fmt.Errorf("invalid %s %q: must be a single safe name matching %s", label, name, safeSingleNameRe.String())
	}
	return nil
}

// ValidateRelativeArtifactPath ensures a relative path stays strictly within
// the artifact directory without traversal, absolute prefixes, or backslashes.
func ValidateRelativeArtifactPath(rel string) error {
	if rel == "" {
		return errors.New("empty relative artifact path")
	}
	if strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") || strings.ContainsRune(rel, 0) {
		return fmt.Errorf("unsafe artifact path %q", rel)
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return fmt.Errorf("unsafe artifact path component in %q", rel)
		}
	}
	return nil
}

// CheckNoDuplicateJSONKeys validates JSON syntax, rejects duplicate keys in any
// object at any nesting depth, and rejects trailing tokens after the root value.
func CheckNoDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := checkJSONValue(dec); err != nil {
		return err
	}
	// Ensure no trailing tokens exist.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("unexpected trailing JSON data after root value")
		}
		return fmt.Errorf("trailing JSON syntax error: %w", err)
	}
	return nil
}

func checkJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON syntax: %w", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("invalid JSON object key: %w", err)
			}
			key, ok := keyTok.(string)
			if !ok {
				return fmt.Errorf("expected JSON object key string, got %T", keyTok)
			}
			if _, dup := seen[key]; dup {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = struct{}{}
			if err := checkJSONValue(dec); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("unterminated JSON object: %w", err)
		}
		if endTok != json.Delim('}') {
			return fmt.Errorf("expected '}', got %v", endTok)
		}
	case '[':
		for dec.More() {
			if err := checkJSONValue(dec); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("unterminated JSON array: %w", err)
		}
		if endTok != json.Delim(']') {
			return fmt.Errorf("expected ']', got %v", endTok)
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
	return nil
}

// DecodeStrict parses JSON while rejecting duplicate keys, unknown fields, and trailing data.
func DecodeStrict(data []byte, dst any) error {
	if err := CheckNoDuplicateJSONKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decode JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

// MarshalPretty serializes a Manifest as deterministic indented JSON ending with a newline.
func (m *Manifest) MarshalPretty() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ValidateSemantic verifies all required fields and invariants on a decoded Manifest.
func (m *Manifest) ValidateSemantic() error {
	if m.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("unsupported manifest schema_version %d (expected %d)", m.SchemaVersion, CurrentSchemaVersion)
	}
	if m.Stage != "stage0" && m.Stage != "stage1" {
		return fmt.Errorf("invalid manifest stage %q (expected stage0 or stage1)", m.Stage)
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", m.CapturedAtUTC); err != nil {
		return fmt.Errorf("invalid captured_at_utc %q: %w", m.CapturedAtUTC, err)
	}
	if err := ValidateSafeName("artifact_name", m.ArtifactName); err != nil {
		return err
	}
	if m.HostLabel != "" {
		if err := ValidateSafeName("host_label", m.HostLabel); err != nil {
			return err
		}
	}

	// Build provenance checks.
	if m.Build.AppName == "" || m.Build.AppVersion == "" || m.Build.BuildIdentity == "" || m.Build.GoVersion == "" {
		return errors.New("manifest build provenance is incomplete")
	}
	if m.Build.Revision == "" {
		return errors.New("manifest build.revision is required")
	}
	if m.Build.Revision != "unstamped" && !buildinfo.IsValidCommitHash(m.Build.Revision) {
		return fmt.Errorf("invalid manifest build.revision %q", m.Build.Revision)
	}
	if m.Build.TrustedBuild && (m.Build.Dirty || !m.Build.Stamped || !buildinfo.IsValidCommitHash(m.Build.Revision)) {
		return errors.New("inconsistent manifest build provenance: trusted_build=true with dirty or unstamped revision")
	}

	if m.Deployment.DeploymentCommit != "" && !buildinfo.IsValidCommitRef(m.Deployment.DeploymentCommit) {
		return fmt.Errorf("invalid manifest deployment.deployment_commit %q", m.Deployment.DeploymentCommit)
	}

	// Source disk & partitions.
	d := m.Source.Disk
	if d.StablePath == "" || d.ResolvedPath == "" || d.KName == "" {
		return errors.New("manifest source.disk identity is incomplete")
	}
	if d.PTType != "gpt" {
		return fmt.Errorf("manifest source.disk.pttype=%q (expected gpt)", d.PTType)
	}
	if d.SizeBytes == 0 || d.LogicalSectorSizeBytes == 0 || d.PhysicalSectorSizeBytes == 0 {
		return errors.New("manifest source.disk geometry sizes must be > 0")
	}

	root := m.Source.RootPartition
	efi := m.Source.EFIPartition
	pers := m.Source.ProtectedPersistentPartition

	if err := validatePartition("root_partition", root, d.KName); err != nil {
		return err
	}
	if root.FSType != "ext4" {
		return fmt.Errorf("manifest root_partition.fstype=%q (expected ext4)", root.FSType)
	}

	if err := validatePartition("efi_partition", efi, d.KName); err != nil {
		return err
	}
	if efi.FSType != "vfat" {
		return fmt.Errorf("manifest efi_partition.fstype=%q (expected vfat)", efi.FSType)
	}
	if !strings.EqualFold(efi.PartType, EFIPartTypeGUID) {
		return fmt.Errorf("manifest efi_partition.parttype=%q (expected %s)", efi.PartType, EFIPartTypeGUID)
	}

	if err := validatePartition("protected_persistent_partition", pers.PartitionRecord, d.KName); err != nil {
		return err
	}
	if pers.Imaged {
		return errors.New("manifest protected_persistent_partition.imaged must be false")
	}

	// Distinct partition identities (PartUUID, resolved path, major:minor) and distinct from whole disk.
	diskMM := fmt.Sprintf("%d:%d", d.Major, d.Minor)
	parts := []PartitionRecord{root, efi, pers.PartitionRecord}
	seenPartUUID := map[string]struct{}{}
	seenPath := map[string]struct{}{}
	seenMM := map[string]struct{}{}
	for _, p := range parts {
		mm := fmt.Sprintf("%d:%d", p.Major, p.Minor)
		if mm == diskMM || p.ResolvedPath == d.ResolvedPath {
			return fmt.Errorf("manifest partition %q collides with whole disk %q", p.ResolvedPath, d.ResolvedPath)
		}
		if _, dup := seenPartUUID[strings.ToLower(p.PartUUID)]; dup {
			return fmt.Errorf("manifest source partitions share duplicate partuuid %q", p.PartUUID)
		}
		seenPartUUID[strings.ToLower(p.PartUUID)] = struct{}{}
		if _, dup := seenPath[p.ResolvedPath]; dup {
			return fmt.Errorf("manifest source partitions share duplicate resolved_path %q", p.ResolvedPath)
		}
		seenPath[p.ResolvedPath] = struct{}{}
		if _, dup := seenMM[mm]; dup {
			return fmt.Errorf("manifest source partitions share duplicate major:minor %s", mm)
		}
		seenMM[mm] = struct{}{}
	}

	// Artifacts.
	if m.Artifacts.RootImage.Path != RootImageFilename {
		return fmt.Errorf("manifest root_image.path=%q (expected %q)", m.Artifacts.RootImage.Path, RootImageFilename)
	}
	if m.Artifacts.RootImage.Format != "partclone.ext4+zstd" {
		return fmt.Errorf("manifest root_image.format=%q (expected partclone.ext4+zstd)", m.Artifacts.RootImage.Format)
	}
	if m.Artifacts.RootImage.CompressedSizeBytes == 0 {
		return errors.New("manifest root_image.compressed_size_bytes must be > 0")
	}
	if m.Artifacts.RootImage.ZstdLevel < 1 || m.Artifacts.RootImage.ZstdLevel > 19 {
		return fmt.Errorf("manifest root_image.zstd_level=%d out of range 1..19", m.Artifacts.RootImage.ZstdLevel)
	}

	if m.Artifacts.EFIImage.Path != EFIImageFilename {
		return fmt.Errorf("manifest efi_image.path=%q (expected %q)", m.Artifacts.EFIImage.Path, EFIImageFilename)
	}
	if m.Artifacts.EFIImage.Format != "raw+zstd" {
		return fmt.Errorf("manifest efi_image.format=%q (expected raw+zstd)", m.Artifacts.EFIImage.Format)
	}
	if m.Artifacts.EFIImage.CompressedSizeBytes == 0 {
		return errors.New("manifest efi_image.compressed_size_bytes must be > 0")
	}
	if m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes == 0 {
		return errors.New("manifest efi_image.expected_uncompressed_size_bytes is required and must be > 0")
	}
	if m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes != efi.SizeBytes {
		return fmt.Errorf("manifest efi_image.expected_uncompressed_size_bytes (%d) does not match source.efi_partition.size_bytes (%d)",
			m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes, efi.SizeBytes)
	}

	if m.Artifacts.GPTBackup.Path != GPTBackupFilename {
		return fmt.Errorf("manifest gpt_backup.path=%q (expected %q)", m.Artifacts.GPTBackup.Path, GPTBackupFilename)
	}
	if m.Artifacts.GPTBackup.SizeBytes == 0 {
		return errors.New("manifest gpt_backup.size_bytes must be > 0")
	}
	if !m.Artifacts.GPTBackup.DisasterRecoveryOnly {
		return errors.New("manifest gpt_backup.disaster_recovery_only must be true")
	}

	if m.ChecksumsFile != ChecksumsFilename {
		return fmt.Errorf("manifest checksums_file=%q (expected %q)", m.ChecksumsFile, ChecksumsFilename)
	}

	seenMeta := map[string]struct{}{}
	for _, mf := range m.Artifacts.MetadataFiles {
		if err := ValidateRelativeArtifactPath(mf); err != nil {
			return fmt.Errorf("manifest metadata_files entry: %w", err)
		}
		if _, dup := seenMeta[mf]; dup {
			return fmt.Errorf("manifest metadata_files contains duplicate entry %q", mf)
		}
		seenMeta[mf] = struct{}{}
	}
	if m.Artifacts.ExternalFiles.PackageManifest != "" {
		if err := ValidateRelativeArtifactPath(m.Artifacts.ExternalFiles.PackageManifest); err != nil {
			return fmt.Errorf("manifest external_files.package_manifest: %w", err)
		}
	}
	if m.Artifacts.ExternalFiles.InventoryMetadata != "" {
		if err := ValidateRelativeArtifactPath(m.Artifacts.ExternalFiles.InventoryMetadata); err != nil {
			return fmt.Errorf("manifest external_files.inventory_metadata: %w", err)
		}
	}

	return nil
}

func validatePartition(name string, p PartitionRecord, diskKName string) error {
	if p.StablePath == "" || p.ResolvedPath == "" || p.KName == "" {
		return fmt.Errorf("manifest source.%s identity is incomplete", name)
	}
	if p.ParentKName != diskKName {
		return fmt.Errorf("manifest source.%s.parent_kname=%q does not match disk kname %q", name, p.ParentKName, diskKName)
	}
	if p.SizeBytes == 0 || p.SectorSizeBytes == 0 {
		return fmt.Errorf("manifest source.%s geometry sizes must be > 0", name)
	}
	if p.PartUUID == "" {
		return fmt.Errorf("manifest source.%s.partuuid is required", name)
	}
	return nil
}
