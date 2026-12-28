package manifest

import (
	"strings"
	"testing"

	"hearthworks/baremetal/imaging/internal/buildinfo"
)

func sampleValidManifest() *Manifest {
	sha256Rev := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return &Manifest{
		SchemaVersion: CurrentSchemaVersion,
		CapturedAtUTC: "2026-12-27T12:00:00Z",
		Stage:         "stage0",
		ArtifactName:  "host01-stage0-20261227T120000Z",
		HostLabel:     "host01",
		Build:         buildinfo.Resolve(sha256Rev, "false", "release", "go1.26.1", "linux", "amd64", nil),
		Deployment: DeploymentProvenance{
			DeploymentCommit: "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
			InstallerID:      "debian-13.0.0-amd64-netinst.iso",
		},
		Source: SourceInfo{
			Disk: DiskRecord{
				StablePath:              "/dev/disk/by-id/nvme-EXAMPLE_0001",
				ResolvedPath:            "/dev/nvme0n1",
				KName:                   "nvme0n1",
				Major:                   259,
				Minor:                   0,
				SizeBytes:               512110190592,
				LogicalSectorSizeBytes:  512,
				PhysicalSectorSizeBytes: 4096,
				PTType:                  "gpt",
			},
			RootPartition: PartitionRecord{
				StablePath:      "/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222",
				ResolvedPath:    "/dev/nvme0n1p2",
				KName:           "nvme0n1p2",
				ParentKName:     "nvme0n1",
				Major:           259,
				Minor:           2,
				SizeBytes:       68719476736,
				StartSector:     2099200,
				SectorSizeBytes: 512,
				FSType:          "ext4",
				PartUUID:        "22222222-2222-4222-8222-222222222222",
			},
			EFIPartition: PartitionRecord{
				StablePath:      "/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111",
				ResolvedPath:    "/dev/nvme0n1p1",
				KName:           "nvme0n1p1",
				ParentKName:     "nvme0n1",
				Major:           259,
				Minor:           1,
				SizeBytes:       1073741824,
				StartSector:     2048,
				SectorSizeBytes: 512,
				FSType:          "vfat",
				PartUUID:        "11111111-1111-4111-8111-111111111111",
				PartType:        EFIPartTypeGUID,
			},
			ProtectedPersistentPartition: ProtectedPartitionRecord{
				PartitionRecord: PartitionRecord{
					StablePath:      "/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333",
					ResolvedPath:    "/dev/nvme0n1p3",
					KName:           "nvme0n1p3",
					ParentKName:     "nvme0n1",
					Major:           259,
					Minor:           3,
					SizeBytes:       442316972032,
					StartSector:     136316928,
					SectorSizeBytes: 512,
					PartUUID:        "33333333-3333-4333-8333-333333333333",
				},
				Imaged: false,
			},
		},
		Destination: DestinationRecord{
			MountTarget:              "/mnt/recovery",
			MountSource:              "/dev/sdc1",
			FSType:                   "ext4",
			BlockAncestryInspectable: true,
		},
		Artifacts: ArtifactsInfo{
			RootImage: RootImageRecord{
				Path:                RootImageFilename,
				Format:              "partclone.ext4+zstd",
				ZstdLevel:           3,
				CompressedSizeBytes: 123456,
			},
			EFIImage: EFIImageRecord{
				Path:                          EFIImageFilename,
				Format:                        "raw+zstd",
				ZstdLevel:                     3,
				CompressedSizeBytes:           4096,
				ExpectedUncompressedSizeBytes: 1073741824,
			},
			GPTBackup: GPTBackupRecord{
				Path:                 GPTBackupFilename,
				SizeBytes:            2048,
				DisasterRecoveryOnly: true,
			},
			MetadataFiles: []string{
				"metadata/lsblk-disk.json",
				"metadata/sfdisk-dump.txt",
				"metadata/sfdisk.json",
				"metadata/sgdisk-print.txt",
			},
		},
		ChecksumsFile: ChecksumsFilename,
	}
}

func TestCheckNoDuplicateJSONKeys(t *testing.T) {
	if err := CheckNoDuplicateJSONKeys([]byte(`{"a":1,"b":{"c":2,"d":[1,{"e":3}]}}`)); err != nil {
		t.Fatalf("unexpected error on valid JSON: %v", err)
	}
	for _, bad := range []string{
		`{"a":1,"a":2}`,
		`{"outer":{"dup":true,"dup":false}}`,
		`{"arr":[{"k":1,"k":2}]}`,
		`{"a":1} {"b":2}`,
	} {
		if err := CheckNoDuplicateJSONKeys([]byte(bad)); err == nil {
			t.Fatalf("expected error for JSON %s", bad)
		}
	}
}

func TestManifestValidateSemantic(t *testing.T) {
	m := sampleValidManifest()
	data, err := m.MarshalPretty()
	if err != nil {
		t.Fatalf("MarshalPretty: %v", err)
	}
	var decoded Manifest
	if err := DecodeStrict(data, &decoded); err != nil {
		t.Fatalf("DecodeStrict: %v", err)
	}
	if err := decoded.ValidateSemantic(); err != nil {
		t.Fatalf("expected valid manifest, got: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Manifest)
		want   string
	}{
		{"bad schema version", func(m *Manifest) { m.SchemaVersion = 99 }, "unsupported manifest schema_version"},
		{"bad stage", func(m *Manifest) { m.Stage = "stage2" }, "invalid manifest stage"},
		{"persistent imaged true", func(m *Manifest) { m.Source.ProtectedPersistentPartition.Imaged = true }, "imaged must be false"},
		{"duplicate partuuid", func(m *Manifest) { m.Source.EFIPartition.PartUUID = m.Source.RootPartition.PartUUID }, "duplicate partuuid"},
		{"duplicate major minor", func(m *Manifest) { m.Source.EFIPartition.Minor = m.Source.RootPartition.Minor }, "duplicate major:minor"},
		{"missing EFI uncompressed size", func(m *Manifest) { m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes = 0 }, "expected_uncompressed_size_bytes"},
		{"mismatched EFI uncompressed size", func(m *Manifest) { m.Artifacts.EFIImage.ExpectedUncompressedSizeBytes = 512 }, "does not match source.efi_partition.size_bytes"},
		{"bad deployment commit", func(m *Manifest) { m.Deployment.DeploymentCommit = "short" }, "deployment_commit"},
		{"unsafe metadata path", func(m *Manifest) { m.Artifacts.MetadataFiles = append(m.Artifacts.MetadataFiles, "../escape") }, "unsafe artifact path"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := sampleValidManifest()
			tc.mutate(c)
			err := c.ValidateSemantic()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
