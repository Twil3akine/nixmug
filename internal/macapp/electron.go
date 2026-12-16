package macapp

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const maxElectronUpdateConfigBytes = 16 << 10
const maxElectronUpdateFeedBytes = 2 << 20

// electronFeedTarget is derived only from a caller-verified app bundle's
// Contents/Resources/app-update.yml. The caller must code-signature-verify
// the bundle before passing these bytes; this parser cannot establish that.
type electronFeedTarget struct {
	Provider string
	FeedURL  string
}

// electronCandidate records manifest claims; it does not verify the manifest,
// the DMG, or its architecture/build. The caller must validate the downloaded
// app bundle against the running app's pinned identity and inspect its slices.
type electronCandidate struct {
	Artifact                 appFeedCandidate
	Version                  string
	RequestedBuild           string
	BuildFromManifest        bool
	ArchitectureFromManifest bool
}

// electronFeedTargetFromAppUpdateConfig accepts a deliberately small flat-YAML
// subset. Only generic HTTPS feeds are supported; GitHub provider semantics,
// runtime overrides, credentials, channels, and signed-manifest keys fail closed.
func electronFeedTargetFromAppUpdateConfig(raw []byte) (electronFeedTarget, error) {
	if len(raw) == 0 || len(raw) > maxElectronUpdateConfigBytes {
		return electronFeedTarget{}, errors.New("app-update.yml exceeds the size limit")
	}
	text := string(raw)
	if strings.Contains(text, "\t") || strings.Contains(text, "\r") {
		return electronFeedTarget{}, errors.New("unsupported app-update.yml format")
	}
	values := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-") {
			return electronFeedTarget{}, fmt.Errorf("line %d of app-update.yml is not a flat scalar", i+1)
		}
		key, value, ok := strings.Cut(line, ": ")
		if !ok || key == "" || value == "" {
			return electronFeedTarget{}, fmt.Errorf("invalid line %d in app-update.yml", i+1)
		}
		if _, exists := values[key]; exists {
			return electronFeedTarget{}, fmt.Errorf("duplicate %s in app-update.yml", key)
		}
		if key != "provider" && key != "url" && key != "updaterCacheDirName" {
			return electronFeedTarget{}, fmt.Errorf("unsupported %s in app-update.yml", key)
		}
		if strings.ContainsAny(value, "\"'[]{}&*!|>@`#") || strings.TrimSpace(value) != value {
			return electronFeedTarget{}, fmt.Errorf("unsupported scalar format for %s in app-update.yml", key)
		}
		values[key] = value
	}
	if values["provider"] != "generic" {
		return electronFeedTarget{}, errors.New("only the generic Electron provider is supported")
	}
	if values["url"] == "" {
		return electronFeedTarget{}, errors.New("generic provider URL is missing")
	}
	u, err := url.Parse(values["url"])
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" {
		return electronFeedTarget{}, errors.New("invalid generic provider HTTPS base URL")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if u.Path != "/" && (!strings.HasSuffix(u.Path, "/") || path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") || strings.Contains(u.Path, "\\")) {
		return electronFeedTarget{}, errors.New("generic provider URL must be a normalized directory URL")
	}
	u.Path = path.Join(u.Path, "latest-mac.yml")
	return electronFeedTarget{Provider: "generic", FeedURL: u.String()}, nil
}

// electronDMGCandidateFromLatestMacYML accepts only the electron-builder
// files[] subset needed for one same-origin DMG. expectedBuild is carried for
// the caller's post-download app-bundle comparison; latest-mac.yml has no
// standard build field, so this function explicitly does not claim it matched.
func electronDMGCandidateFromLatestMacYML(feedURL, expectedVersion, expectedBuild, arch string, raw []byte) (electronCandidate, error) {
	if len(raw) == 0 || len(raw) > maxElectronUpdateFeedBytes {
		return electronCandidate{}, errors.New("latest-mac.yml exceeds the size limit")
	}
	if expectedVersion == "" || expectedBuild == "" || arch != "arm64" {
		return electronCandidate{}, errors.New("expected version/build/arm64 metadata is missing")
	}
	base, err := url.Parse(feedURL)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Opaque != "" || base.RawPath != "" || path.Base(base.Path) != "latest-mac.yml" {
		return electronCandidate{}, errors.New("invalid known latest-mac.yml URL")
	}
	baseDir, _ := path.Split(base.Path)
	lines := strings.Split(string(raw), "\n")
	var version string
	versionCount, filesCount := 0, 0
	inFiles := false
	type file struct {
		url, sha512 string
		size        int64
		seen        map[string]bool
	}
	var entries []file
	var current *file
	for i, line := range lines {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			inFiles = false
			current = nil
			if line == "files:" {
				filesCount++
				inFiles = true
				continue
			}
			k, v, ok := strings.Cut(line, ": ")
			if !ok {
				return electronCandidate{}, fmt.Errorf("manifest line %d is unsupported", i+1)
			}
			switch k {
			case "version":
				versionCount++
				version = v
			case "files":
				return electronCandidate{}, errors.New("files YAML shape unsupported")
			case "path", "sha512", "releaseDate": // legacy aliases are ignored; files[] is authoritative.
			case "signature", "signatures", "updateManifestPublicKey":
				return electronCandidate{}, errors.New("signed electron manifest is not supported by this parser")
			default:
				return electronCandidate{}, fmt.Errorf("manifest field %s is not supported", k)
			}
			continue
		}
		if !inFiles {
			return electronCandidate{}, fmt.Errorf("manifest line %d is unexpectedly indented", i+1)
		}
		if strings.HasPrefix(line, "  - ") {
			k, v, ok := strings.Cut(strings.TrimPrefix(line, "  - "), ": ")
			if !ok || k != "url" || v == "" {
				return electronCandidate{}, errors.New("files entry must begin with a url")
			}
			entries = append(entries, file{url: v, seen: map[string]bool{"url": true}})
			current = &entries[len(entries)-1]
			continue
		}
		if !strings.HasPrefix(line, "    ") || current == nil {
			return electronCandidate{}, fmt.Errorf("files line %d has unsupported indentation", i+1)
		}
		k, v, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if !ok || v == "" {
			return electronCandidate{}, fmt.Errorf("files field on line %d is invalid", i+1)
		}
		if k != "sha512" && k != "size" {
			return electronCandidate{}, fmt.Errorf("files field %s is not supported", k)
		}
		if current.seen[k] {
			return electronCandidate{}, fmt.Errorf("files field %s is duplicated", k)
		}
		current.seen[k] = true
		if k == "sha512" {
			current.sha512 = v
		} else {
			current.size, err = strconv.ParseInt(v, 10, 64)
			if err != nil || current.size <= 0 {
				return electronCandidate{}, errors.New("files size is invalid")
			}
		}
	}
	if versionCount != 1 || version != expectedVersion {
		return electronCandidate{}, errors.New("manifest version does not match target app version")
	}
	if filesCount != 1 {
		return electronCandidate{}, errors.New("manifest files[] is missing or ambiguous")
	}
	var candidates []appFeedCandidate
	for _, entry := range entries {
		if path.Ext(entry.url) != ".dmg" {
			continue
		}
		if !entry.seen["sha512"] || !entry.seen["size"] {
			return electronCandidate{}, errors.New("DMG entry lacks its own sha512/size")
		}
		if _, err := decodeFeedSHA512(entry.sha512); err != nil {
			return electronCandidate{}, err
		}
		u, err := resolveElectronArtifact(base, baseDir, entry.url)
		if err != nil {
			return electronCandidate{}, err
		}
		candidates = append(candidates, appFeedCandidate{URL: u, Size: entry.size, SHA512: entry.sha512})
	}
	if len(candidates) != 1 {
		return electronCandidate{}, fmt.Errorf("single DMG candidate required, got %d", len(candidates))
	}
	return electronCandidate{Artifact: candidates[0], Version: version, RequestedBuild: expectedBuild, BuildFromManifest: false, ArchitectureFromManifest: false}, nil
}

func resolveElectronArtifact(feed *url.URL, feedDir, reference string) (string, error) {
	if strings.Contains(reference, "\\") {
		return "", errors.New("artifact URL with backslash is rejected")
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return "", errors.New("artifact URL is invalid")
	}
	if ref.User != nil || ref.RawQuery != "" || ref.Fragment != "" || ref.Opaque != "" {
		return "", errors.New("artifact URL with credentials/query/fragment is unsupported")
	}
	for _, segment := range strings.Split(ref.Path, "/") {
		if segment == ".." || segment == "." {
			return "", errors.New("artifact URL must use a normalized path")
		}
	}
	u := feed.ResolveReference(ref)
	if u.Scheme != "https" || u.Host != feed.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || path.Ext(u.Path) != ".dmg" || !strings.HasPrefix(u.Path, feedDir) || path.Clean(u.Path) != u.Path {
		return "", errors.New("artifact URL is outside the pinned HTTPS feed origin/path")
	}
	return u.String(), nil
}
