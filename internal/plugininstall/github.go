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
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"quailcrate/internal/update"
)

const (
	metadataLimit   = 2 << 20
	downloadLimit   = 128 << 20
	manifestLimit   = 64 << 10
	metadataTimeout = 20 * time.Second
	downloadTimeout = 3 * time.Minute
)

type githubRelease struct {
	Tag        string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type archiveSource struct {
	downloads   []archiveDownload
	asset       string
	checksumURL string
	sourceCode  bool
}

type archiveDownload struct {
	address string
	ref     string
	subdir  string
}

func githubClient(base *http.Client) *http.Client {
	client := http.Client{Transport: http.DefaultTransport}
	if base != nil {
		client = *base
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || !validGitHubURL(req.URL) {
			return errors.New("invalid GitHub redirect")
		}
		if base != nil && base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	return &client
}

type githubStatus int

func (status githubStatus) Error() string {
	return fmt.Sprintf("GitHub returned HTTP %d", status)
}

// IsOfficialSource reports whether a GitHub Release or seed source belongs to the official SuperQuail organization.
func IsOfficialSource(owner string, sourceCode bool) bool {
	return !sourceCode && strings.EqualFold(owner, "superquail")
}

type InstalledSource struct {
	ID               string
	SourceURL        string
	RepoOwner        string
	RepoName         string
	RefOrTag         string
	AssetName        string
	InstalledVersion string
	Runtime          string
	CheckETag        string
}

type UpdateCheck struct {
	Trackable        bool
	NotModified      bool
	Official         bool
	ETag             string
	AvailableVersion string
	AvailableRef     string
	AvailableAsset   string
	HasChecksum      bool
}

type UpdateCheckResult struct {
	Check UpdateCheck
	Err   error
}

func rawGitHubClient(base *http.Client) *http.Client {
	client := http.Client{Transport: http.DefaultTransport}
	if base != nil {
		client = *base
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || !validRawGitHubURL(req.URL) {
			return errors.New("invalid GitHub raw redirect")
		}
		if base != nil && base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	return &client
}

func validRawGitHubURL(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && u.Opaque == "" && u.Port() == "" &&
		strings.EqualFold(u.Host, "raw.githubusercontent.com")
}

func openGitHubWithHeaders(ctx context.Context, client *http.Client, address, etag string, allowRaw bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, failure(ErrorNetwork, "", err)
	}
	validURL := validGitHubURL(req.URL)
	if allowRaw {
		validURL = validRawGitHubURL(req.URL)
	}
	if !validURL {
		return nil, failure(ErrorNetwork, "", errors.New("invalid GitHub download URL"))
	}
	req.Header.Set("User-Agent", "QuailCrate-PluginInstaller")
	if strings.EqualFold(req.URL.Host, "api.github.com") {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := client.Do(req)
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			// A redirected asset URL may contain a short-lived signature.
			err = requestErr.Err
		}
		return nil, failure(ErrorNetwork, "", err)
	}
	if res.StatusCode != http.StatusOK && (etag == "" || res.StatusCode != http.StatusNotModified) {
		res.Body.Close()
		responseURL := req.URL
		if res.Request != nil {
			responseURL = res.Request.URL
		}
		if strings.EqualFold(responseURL.Host, "api.github.com") &&
			(res.StatusCode == http.StatusTooManyRequests ||
				(res.StatusCode == http.StatusForbidden && (res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""))) {
			return nil, failure(ErrorRateLimit, "", githubStatus(res.StatusCode))
		}
		return nil, githubStatus(res.StatusCode)
	}
	return res, nil
}

func openGitHub(ctx context.Context, client *http.Client, address string) (*http.Response, error) {
	return openGitHubWithHeaders(ctx, client, address, "", false)
}

func readGitHubMetadataConditional(ctx context.Context, client *http.Client, address, etag string, limit int64, allowRaw bool) (body []byte, newETag string, notModified bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()
	res, err := openGitHubWithHeaders(ctx, client, address, etag, allowRaw)
	if err != nil {
		return nil, "", false, err
	}
	defer res.Body.Close()
	newETag = strings.TrimSpace(res.Header.Get("ETag"))
	if res.StatusCode == http.StatusNotModified {
		if newETag == "" {
			newETag = etag
		}
		return nil, newETag, true, nil
	}
	if res.ContentLength > limit {
		return nil, "", false, errors.New("GitHub metadata exceeds the size limit")
	}
	body, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, "", false, err
	}
	if int64(len(body)) > limit {
		return nil, "", false, errors.New("GitHub metadata exceeds the size limit")
	}
	return body, newETag, false, nil
}

func readGitHubMetadata(ctx context.Context, client *http.Client, address string, limit int64) ([]byte, error) {
	body, _, _, err := readGitHubMetadataConditional(ctx, client, address, "", limit, false)
	return body, err
}

func resolveArchive(ctx context.Context, client *http.Client, spec SourceSpec) (archiveSource, error) {
	repository := spec.repositoryURL()
	switch spec.Kind {
	case KindDirectAsset:
		return archiveSource{downloads: []archiveDownload{{address: spec.URL, ref: spec.Ref}}, asset: spec.Asset}, nil
	case KindTreeArchive:
		return archiveSource{downloads: treeDownloads(spec), sourceCode: true}, nil
	case KindReleaseTag:
		apiURL := "https://api.github.com/repos/" + spec.Owner + "/" + spec.Repo + "/releases/tags/" + url.PathEscape(spec.Ref)
		body, err := readGitHubMetadata(ctx, client, apiURL, metadataLimit)
		if err != nil {
			return archiveSource{}, failure(ErrorRelease, "", err)
		}
		var release githubRelease
		if err := json.Unmarshal(body, &release); err != nil {
			return archiveSource{}, failure(ErrorRelease, "", err)
		}
		if release.Draft || !validRef(release.Tag) || spec.Ref != release.Tag {
			return archiveSource{}, failure(ErrorRelease, "", errors.New("invalid GitHub release metadata"))
		}
		if len(release.Assets) == 0 {
			address := repository + "/archive/refs/tags/" + escapePath(release.Tag) + ".zip"
			return archiveSource{downloads: []archiveDownload{{address: address, ref: release.Tag}}, sourceCode: true}, nil
		}
		return archiveSourceFromRelease(spec, release)
	}

	releases, _, _, err := fetchReleases(ctx, client, spec.Owner, spec.Repo, "")
	if err != nil {
		if errors.Is(err, githubStatus(http.StatusNotFound)) && !spec.latestOnly {
			return archiveSource{downloads: []archiveDownload{{address: repository + "/archive/HEAD.zip", ref: "HEAD"}}, sourceCode: true}, nil
		}
		return archiveSource{}, failure(ErrorRelease, "", err)
	}
	release, ok := selectInstallRelease(releases)
	if !ok {
		if !spec.latestOnly {
			return archiveSource{downloads: []archiveDownload{{address: repository + "/archive/HEAD.zip", ref: "HEAD"}}, sourceCode: true}, nil
		}
		return archiveSource{}, failure(ErrorRelease, "", errors.New("repository has no published releases"))
	}
	return archiveSourceFromRelease(spec, release)
}

func archiveSourceFromRelease(spec SourceSpec, release githubRelease) (archiveSource, error) {
	name, err := pickAsset(release.Assets)
	if err != nil {
		return archiveSource{}, err
	}
	return archiveSource{
		downloads:   []archiveDownload{{address: spec.assetURL(release.Tag, name), ref: release.Tag}},
		asset:       name,
		checksumURL: releaseChecksumURL(spec, release, name),
	}, nil
}

func releaseChecksumURL(spec SourceSpec, release githubRelease, assetName string) string {
	for _, asset := range release.Assets {
		if asset.available() && asset.Name == assetName+".sha256" {
			return spec.assetURL(release.Tag, asset.Name)
		}
	}
	return ""
}

func fetchReleases(ctx context.Context, client *http.Client, owner, repo, etag string) (releases []githubRelease, newETag string, notModified bool, err error) {
	apiURL := "https://api.github.com/repos/" + owner + "/" + repo + "/releases?per_page=20"
	body, newETag, notModified, err := readGitHubMetadataConditional(ctx, client, apiURL, etag, metadataLimit, false)
	if err != nil || notModified {
		return nil, newETag, notModified, err
	}
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, "", false, failure(ErrorRelease, "", err)
	}
	return releases, newETag, false, nil
}

func selectInstallRelease(releases []githubRelease) (githubRelease, bool) {
	var best githubRelease
	var bestHasZip, bestStable, found bool
	for _, entry := range releases {
		if entry.Draft || !validRef(entry.Tag) {
			continue
		}
		hasZip := hasAnyZipAsset(entry.Assets)
		stable := !entry.Prerelease && !update.IsPrerelease(entry.Tag)
		if !found || betterInstallRelease(entry, hasZip, stable, best, bestHasZip, bestStable) {
			best, bestHasZip, bestStable, found = entry, hasZip, stable, true
		}
	}
	return best, found
}

func betterInstallRelease(candidate githubRelease, candZip, candStable bool, current githubRelease, curZip, curStable bool) bool {
	if candZip != curZip {
		return candZip
	}
	if candStable != curStable {
		return candStable
	}
	if update.ValidVersion(candidate.Tag) && update.ValidVersion(current.Tag) {
		return update.Newer(candidate.Tag, current.Tag)
	}
	return false
}

func hasAnyZipAsset(assets []githubAsset) bool {
	for _, asset := range assets {
		if asset.available() && zipName(asset.Name) {
			return true
		}
	}
	return false
}

func hasExactAsset(assets []githubAsset, name string) bool {
	if name == "" {
		return false
	}
	for _, asset := range assets {
		if asset.available() && asset.Name == name {
			return true
		}
	}
	return false
}

// CheckUpdate probes GitHub for a newer version of a single installed plugin.
func CheckUpdate(ctx context.Context, client *http.Client, source InstalledSource) (UpdateCheck, error) {
	res := CheckUpdatesBatch(ctx, client, []InstalledSource{source})[source.ID]
	return res.Check, res.Err
}

// CheckUpdatesBatch checks updates for multiple installed plugins while deduplicating
// GitHub Releases API calls per repository and honoring ETag conditional caching.
func CheckUpdatesBatch(ctx context.Context, baseClient *http.Client, sources []InstalledSource) map[string]UpdateCheckResult {
	results := make(map[string]UpdateCheckResult, len(sources))
	client := githubClient(baseClient)
	rawClient := rawGitHubClient(baseClient)

	type parsedItem struct {
		source InstalledSource
		spec   SourceSpec
	}
	type repoFetch struct {
		releases    []githubRelease
		etag        string
		notModified bool
		notFound    bool
		err         error
	}

	releaseGroups := make(map[string][]parsedItem)
	var treeItems []parsedItem

	for _, source := range sources {
		spec, err := ParseSource(source.SourceURL)
		if err != nil || !update.ValidVersion(source.InstalledVersion) {
			results[source.ID] = UpdateCheckResult{}
			continue
		}
		if spec.Kind == KindTreeArchive {
			if len(spec.Ref) == 40 && commitPattern.MatchString(spec.Ref) && spec.treeRefKind == "" {
				results[source.ID] = UpdateCheckResult{}
				continue
			}
			treeItems = append(treeItems, parsedItem{source: source, spec: spec})
			continue
		}
		key := spec.Owner + "/" + spec.Repo
		releaseGroups[key] = append(releaseGroups[key], parsedItem{source: source, spec: spec})
	}

	fetchedRepos := make(map[string]repoFetch, len(releaseGroups))
	for key, group := range releaseGroups {
		if ctx.Err() != nil {
			for _, item := range group {
				results[item.source.ID] = UpdateCheckResult{Check: UpdateCheck{Trackable: true}, Err: failure(ErrorNetwork, "", ctx.Err())}
			}
			continue
		}
		// Only send If-None-Match if every source in this repo group shares the same ETag
		// and does not need a fresh fallback scan.
		sharedETag := group[0].source.CheckETag
		for _, item := range group[1:] {
			if item.source.CheckETag != sharedETag {
				sharedETag = ""
				break
			}
		}
		owner, repo, _ := strings.Cut(key, "/")
		releases, newETag, notModified, err := fetchReleases(ctx, client, owner, repo, sharedETag)
		var fetch repoFetch
		if errors.Is(err, githubStatus(http.StatusNotFound)) {
			fetch = repoFetch{notFound: true}
		} else if err != nil {
			fetch = repoFetch{err: failure(ErrorRelease, "", err)}
		} else {
			fetch = repoFetch{releases: releases, etag: newETag, notModified: notModified}
		}
		fetchedRepos[key] = fetch

		for _, item := range group {
			official := IsOfficialSource(item.spec.Owner, false)
			// Head-fallback Lua repos check HEAD/manifest.json if the repository still has no releases.
			headFallback := item.spec.Kind == KindRepoLatest && !item.spec.latestOnly && item.source.RefOrTag == "HEAD" && item.source.AssetName == ""
			if fetch.notFound || (!fetch.notModified && fetch.err == nil && len(fetch.releases) == 0) {
				if headFallback {
					check, err := checkRawManifestUpdate(ctx, rawClient, item.source, item.spec, "HEAD", "", "")
					results[item.source.ID] = UpdateCheckResult{Check: check, Err: err}
					continue
				}
				results[item.source.ID] = UpdateCheckResult{Check: UpdateCheck{Trackable: true, Official: official}}
				continue
			}
			if fetch.err != nil {
				results[item.source.ID] = UpdateCheckResult{Check: UpdateCheck{Trackable: true, Official: official}, Err: fetch.err}
				continue
			}
			if fetch.notModified {
				results[item.source.ID] = UpdateCheckResult{Check: UpdateCheck{
					Trackable: true, NotModified: true, Official: official, ETag: sharedETag,
				}}
				continue
			}
			check, err := evaluateReleaseUpdates(item.source, item.spec, fetch.releases, fetch.etag)
			if err == nil && check.AvailableVersion == "" && headFallback {
				if rawCheck, rawErr := checkRawManifestUpdate(ctx, rawClient, item.source, item.spec, "HEAD", "", ""); rawErr == nil {
					check = rawCheck
				}
			}
			results[item.source.ID] = UpdateCheckResult{Check: check, Err: err}
		}
	}

	for _, item := range treeItems {
		if ctx.Err() != nil {
			results[item.source.ID] = UpdateCheckResult{Check: UpdateCheck{Trackable: true}, Err: failure(ErrorNetwork, "", ctx.Err())}
			continue
		}
		check, err := checkRawManifestUpdate(ctx, rawClient, item.source, item.spec, item.spec.Ref, item.spec.Subdir, item.source.CheckETag)
		results[item.source.ID] = UpdateCheckResult{Check: check, Err: err}
	}
	return results
}

func evaluateReleaseUpdates(source InstalledSource, spec SourceSpec, releases []githubRelease, etag string) (UpdateCheck, error) {
	official := IsOfficialSource(spec.Owner, false)
	out := UpdateCheck{Trackable: true, Official: official, ETag: etag}
	localStable := !update.IsPrerelease(source.InstalledVersion)

	var best githubRelease
	var bestAsset string
	var bestHasChecksum, found bool

	for _, entry := range releases {
		if entry.Draft || !validRef(entry.Tag) || !update.ValidVersion(entry.Tag) {
			continue
		}
		if localStable && (entry.Prerelease || update.IsPrerelease(entry.Tag)) {
			continue
		}
		if !update.Newer(entry.Tag, source.InstalledVersion) {
			continue
		}
		if found && !update.Newer(entry.Tag, best.Tag) {
			continue
		}
		asset, err := pickReleaseAssetForUpdate(entry.Assets, source.AssetName, source.Runtime)
		if err != nil {
			var known *Error
			if errors.As(err, &known) && known.Code == ErrorAmbiguousAssets {
				return out, err
			}
			continue
		}
		best = entry
		bestAsset = asset
		bestHasChecksum = asset != "" && releaseChecksumURL(spec, entry, asset) != ""
		found = true
	}
	if !found {
		return out, nil
	}
	out.AvailableVersion = strings.TrimPrefix(best.Tag, "v")
	out.AvailableRef = best.Tag
	out.AvailableAsset = bestAsset
	out.HasChecksum = bestHasChecksum
	return out, nil
}

func pickReleaseAssetForUpdate(assets []githubAsset, preferredAsset, runtime string) (string, error) {
	if len(assets) == 0 && runtime == "lua" {
		return "", nil
	}
	name, err := pickAsset(assets)
	if err == nil {
		return name, nil
	}
	var known *Error
	if errors.As(err, &known) && known.Code == ErrorAmbiguousAssets && hasExactAsset(assets, preferredAsset) {
		return preferredAsset, nil
	}
	return "", err
}

func rawManifestURL(spec SourceSpec) string {
	ref := escapePath(spec.Ref)
	if spec.treeRefKind != "" {
		ref = "refs/" + spec.treeRefKind + "/" + ref
	}
	base := "https://raw.githubusercontent.com/" + spec.Owner + "/" + spec.Repo + "/" + ref + "/"
	if spec.Subdir != "" {
		base += escapePath(spec.Subdir) + "/"
	}
	return base + "manifest.json"
}

func checkRawManifestUpdate(ctx context.Context, client *http.Client, source InstalledSource, spec SourceSpec, ref, subdir, etag string) (UpdateCheck, error) {
	out := UpdateCheck{Trackable: true}
	urlSpec := spec
	urlSpec.Ref, urlSpec.Subdir = ref, subdir
	address := rawManifestURL(urlSpec)
	body, newETag, notModified, err := readGitHubMetadataConditional(ctx, client, address, etag, manifestLimit, true)
	if err != nil {
		if errors.Is(err, githubStatus(http.StatusNotFound)) {
			return out, nil
		}
		return out, failure(ErrorRelease, "", err)
	}
	if notModified {
		out.NotModified = true
		out.ETag = newETag
		return out, nil
	}
	out.ETag = newETag
	var manifest struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Runtime string `json:"runtime"`
	}
	if !utf8.Valid(body) || json.Unmarshal(body, &manifest) != nil {
		return out, failure(ErrorPackage, "", errors.New("remote manifest.json is invalid"))
	}
	if manifest.ID != source.ID || !update.ValidVersion(manifest.Version) {
		return out, nil
	}
	if manifest.Runtime == "dll" {
		// DLL plugins cannot update via source branch archives.
		return out, nil
	}
	if update.Newer(manifest.Version, source.InstalledVersion) {
		out.AvailableVersion = strings.TrimPrefix(manifest.Version, "v")
		out.AvailableRef = ref
	}
	return out, nil
}

func treeDownloads(spec SourceSpec) []archiveDownload {
	var downloads []archiveDownload
	archive := spec.repositoryURL() + "/archive/"
	ref, subdir := spec.Ref, spec.Subdir
	kinds := []string{"heads", "tags"}
	if spec.treeRefKind != "" {
		kinds = []string{spec.treeRefKind}
	}
	// GitHub tree URLs also use literal slashes in ref names. Try the shortest
	// ref first so ordinary branch/subdirectory links need one archive request.
	tryLongerRefs := !strings.Contains(ref, "/")
	for attempt := 0; attempt < 8; attempt++ {
		escaped := escapePath(ref) + ".zip"
		for _, kind := range kinds {
			address := archive + "refs/" + kind + "/" + escaped
			downloads = append(downloads, archiveDownload{address, ref, subdir})
		}
		if spec.treeRefKind == "" && commitPattern.MatchString(ref) {
			downloads = append(downloads, archiveDownload{archive + escaped, ref, subdir})
		}
		if subdir == "" || !tryLongerRefs {
			break
		}
		next, rest, _ := strings.Cut(subdir, "/")
		ref, subdir = ref+"/"+next, rest
		if !validRef(ref) {
			break
		}
	}
	return downloads
}

func (a githubAsset) available() bool {
	return (a.State == "uploaded" || a.State == "") && validAssetName(a.Name)
}

func pickAsset(assets []githubAsset) (string, error) {
	var best []string
	priority := 0
	for _, asset := range assets {
		if !asset.available() || !zipName(asset.Name) {
			continue
		}
		name := strings.ToLower(asset.Name)
		rank := 1
		switch {
		case strings.HasSuffix(name, ".qcplugin.zip"):
			rank = 3
		case strings.HasSuffix(name, "-windows-amd64.zip"), strings.HasSuffix(name, "_windows_amd64.zip"):
			rank = 2
		}
		if rank > priority {
			priority, best = rank, best[:0]
		}
		if rank == priority {
			best = append(best, asset.Name)
		}
	}
	switch len(best) {
	case 0:
		return "", failure(ErrorAssets, "", errors.New("release has no uploaded ZIP assets"))
	case 1:
		return best[0], nil
	default:
		sort.Strings(best)
		return "", failure(ErrorAmbiguousAssets, strings.Join(best, ", "), errors.New("release has multiple matching ZIP assets"))
	}
}

func downloadArchive(ctx context.Context, client *http.Client, source archiveSource, dst io.Writer) (archiveDownload, error) {
	var checksum []byte
	if source.checksumURL != "" {
		body, err := readGitHubMetadata(ctx, client, source.checksumURL, 8<<10)
		if err != nil {
			return archiveDownload{}, failure(ErrorChecksum, "", err)
		}
		fields := strings.Fields(string(body))
		if len(fields) == 0 {
			return archiveDownload{}, failure(ErrorChecksum, "", errors.New("the release checksum is empty"))
		}
		checksum, err = hex.DecodeString(fields[0])
		if err != nil || len(checksum) != sha256.Size {
			return archiveDownload{}, failure(ErrorChecksum, "", errors.New("invalid SHA-256 checksum"))
		}
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	for i, download := range source.downloads {
		res, err := openGitHub(ctx, client, download.address)
		if errors.Is(err, githubStatus(http.StatusNotFound)) && i+1 < len(source.downloads) {
			continue
		}
		if err != nil {
			return archiveDownload{}, failure(ErrorDownload, "", err)
		}
		defer res.Body.Close()
		if res.ContentLength > downloadLimit {
			return archiveDownload{}, failure(ErrorDownload, "", errors.New("ZIP download exceeds the 128 MiB limit"))
		}
		hash := sha256.New()
		writer := dst
		if checksum != nil {
			writer = io.MultiWriter(dst, hash)
		}
		size, err := io.Copy(writer, io.LimitReader(res.Body, downloadLimit))
		if err != nil {
			return archiveDownload{}, failure(ErrorDownload, "", err)
		}
		if size == downloadLimit {
			n, err := io.CopyN(io.Discard, res.Body, 1)
			if n != 0 {
				return archiveDownload{}, failure(ErrorDownload, "", errors.New("ZIP download exceeds the 128 MiB limit"))
			}
			if err != io.EOF {
				return archiveDownload{}, failure(ErrorDownload, "", err)
			}
		}
		if checksum != nil && !bytes.Equal(checksum, hash.Sum(nil)) {
			return archiveDownload{}, failure(ErrorChecksum, "", errors.New("downloaded ZIP does not match the release SHA-256 checksum"))
		}
		return download, nil
	}
	return archiveDownload{}, failure(ErrorDownload, "", errors.New("no ZIP download URL"))
}
