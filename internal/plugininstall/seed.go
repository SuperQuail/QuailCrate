package plugininstall

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type SeedIndex struct {
	SchemaVersion int         `json:"schemaVersion"`
	Seeds         []SeedEntry `json:"seeds"`
}

type SeedEntry struct {
	ID             string `json:"id"`
	Repo           string `json:"repo"`
	Tag            string `json:"tag"`
	Asset          string `json:"asset"`
	SHA256         string `json:"sha256"`
	DefaultEnabled bool   `json:"defaultEnabled"`
}

// LoadSeedIndex reads and validates <seedsDir>/index.json when present.
func LoadSeedIndex(seedsDir string) ([]SeedEntry, error) {
	if seedsDir == "" {
		return nil, nil
	}
	indexPath := filepath.Join(seedsDir, "index.json")
	info, err := os.Lstat(indexPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > metadataLimit {
		return nil, errors.New("seed index is not a valid regular file")
	}
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, errors.New("seed index must be UTF-8 JSON")
	}
	var index SeedIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("parse seed index: %w", err)
	}
	if index.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported seed index schemaVersion %d", index.SchemaVersion)
	}
	seen := make(map[string]bool, len(index.Seeds))
	out := make([]SeedEntry, 0, len(index.Seeds))
	for _, entry := range index.Seeds {
		if err := validateSeedEntry(&entry); err != nil {
			return nil, err
		}
		if seen[entry.ID] {
			return nil, fmt.Errorf("duplicate seed plugin id %q", entry.ID)
		}
		seen[entry.ID] = true
		out = append(out, entry)
	}
	return out, nil
}

func validateSeedEntry(entry *SeedEntry) error {
	if !validArchiveComponent(entry.ID) || entry.ID == "quailcrate" || strings.HasPrefix(entry.ID, "quailcrate.") {
		return fmt.Errorf("invalid seed plugin id %q", entry.ID)
	}
	spec, err := ParseSource(entry.Repo)
	if err != nil || spec.Kind != KindRepoLatest || spec.latestOnly {
		return fmt.Errorf("seed %q must specify an owner/repo repository", entry.ID)
	}
	if !validRef(entry.Tag) {
		return fmt.Errorf("seed %q has invalid tag %q", entry.ID, entry.Tag)
	}
	if !validAssetName(entry.Asset) || !zipName(entry.Asset) {
		return fmt.Errorf("seed %q has invalid asset name %q", entry.ID, entry.Asset)
	}
	entry.SHA256 = strings.ToLower(strings.TrimSpace(entry.SHA256))
	sum, err := hex.DecodeString(entry.SHA256)
	if err != nil || len(sum) != sha256.Size {
		return fmt.Errorf("seed %q has invalid SHA-256 digest", entry.ID)
	}
	return nil
}

// StageSeed verifies the bundled seed ZIP against its manifest SHA-256 and extracts
// it into an isolated staging directory ready for CommitSwap.
func (i Installer) StageSeed(ctx context.Context, seedsDir string, entry SeedEntry) (StagedPlugin, error) {
	if i.CacheDir == "" {
		return StagedPlugin{}, failure(ErrorFilesystem, "", errors.New("plugin installer cache directory is missing"))
	}
	if err := validateSeedEntry(&entry); err != nil {
		return StagedPlugin{}, failure(ErrorPackage, "", err)
	}
	spec, err := ParseSource(entry.Repo)
	if err != nil {
		return StagedPlugin{}, err
	}
	zipPath := filepath.Join(seedsDir, entry.ID+".zip")
	info, err := os.Lstat(zipPath)
	if err != nil {
		return StagedPlugin{}, failure(ErrorFilesystem, "", err)
	}
	if !info.Mode().IsRegular() || info.Size() > downloadLimit {
		return StagedPlugin{}, failure(ErrorArchive, "", fmt.Errorf("seed archive %s is invalid or exceeds size limit", entry.ID))
	}
	expectedSum, _ := hex.DecodeString(entry.SHA256)
	actualSum, err := hashArchiveFile(zipPath)
	if err != nil {
		return StagedPlugin{}, failure(ErrorFilesystem, "", err)
	}
	if !bytes.Equal(expectedSum, actualSum) {
		return StagedPlugin{}, failure(ErrorChecksum, "", fmt.Errorf("seed archive %s failed SHA-256 verification", entry.ID))
	}
	logger := i.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(i.CacheDir, 0700); err != nil {
		return StagedPlugin{}, failure(ErrorFilesystem, "", err)
	}
	work, err := os.MkdirTemp(i.CacheDir, "plugin-seed-")
	if err != nil {
		return StagedPlugin{}, failure(ErrorFilesystem, "", err)
	}
	packageDir := filepath.Join(work, "package")
	cleanup := newStageCleanup(logger, packageDir, work)
	success := false
	defer func() {
		if !success {
			cleanup()
		}
	}()
	if err := os.Mkdir(packageDir, 0700); err != nil {
		return StagedPlugin{}, failure(ErrorFilesystem, "", err)
	}
	if err := extractArchive(ctx, zipPath, packageDir, "", maxExtractedBytes); err != nil {
		return StagedPlugin{}, err
	}
	pkg, err := i.inspectStagedPackage(ctx, logger, packageDir, false, entry.ID)
	if err != nil {
		return StagedPlugin{}, err
	}
	success = true
	return StagedPlugin{
		Package:   pkg,
		Source:    spec,
		RefOrTag:  entry.Tag,
		AssetName: entry.Asset,
		Official:  IsOfficialSource(spec.Owner, false),
		Cleanup:   cleanup,
	}, nil
}

func hashArchiveFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
