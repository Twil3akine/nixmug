package macapp

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var archiveVersion = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,79}$`)

// ReleaseURL uses only literal version fields in the path of a previously
// approved HTTPS source. Identity and contents still require verification.
func ReleaseURL(source, oldVersion, oldBuild, version, build string) (string, error) {
	manual := errors.New("supply the exact publisher archive with --from")
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return "", manual
	}
	if !archiveVersion.MatchString(version) || !archiveVersion.MatchString(oldVersion) {
		return "", manual
	}
	// Match fields against the original path. A replacement can itself
	// contain the old build number and must not be rewritten a second time.
	var fields []string
	if oldVersion != version {
		if !strings.Contains(u.Path, oldVersion) || !strings.Contains(oldVersion, ".") {
			return "", manual
		}
		fields = append(fields, oldVersion, version)
	}
	if oldBuild == oldVersion && build == version {
		oldBuild = ""
	}
	if oldBuild != "" && oldBuild != build {
		if !archiveVersion.MatchString(build) || !archiveVersion.MatchString(oldBuild) || !strings.Contains(strings.ReplaceAll(u.Path, oldVersion, ""), oldBuild) {
			return "", manual
		}
		fields = append(fields, oldBuild, build)
	}
	u.Path = strings.NewReplacer(fields...).Replace(u.Path)
	return u.String(), nil
}

func installedReleaseURL(old Record, disk diskIdentity) (string, error) {
	build := ""
	u, err := url.Parse(old.SourceURL)
	if err == nil && len(old.BundleBuild) >= 4 && strings.Contains(strings.ReplaceAll(u.Path, old.BundleVersion, ""), old.BundleBuild) {
		build = old.BundleBuild
	}
	return ReleaseURL(old.SourceURL, old.BundleVersion, build, disk.Version, disk.Build)
}

func exactRelease(old Record, disk diskIdentity, source string) (Record, string, func(), error) {
	var empty Record
	if old.AdHoc || old.TeamID == "" || old.SparklePublicKey != "" {
		return empty, "", nil, errors.New("a trusted publisher feed is required")
	}
	if source == "" {
		if old.SourceKind != "direct-https" {
			return empty, "", nil, ErrNoUpdateFeed
		}
		u, e := installedReleaseURL(old, disk)
		if e != nil {
			return empty, "", nil, e
		}
		source = u
	}
	rec, path, cleanup, err := prepareDirectAppSource(source, old.Placement)
	if err != nil {
		return empty, "", nil, err
	}
	if rec.TeamID != old.TeamID || rec.BundleID != old.BundleID || rec.BundleName != old.BundleName || rec.BundleVersion != disk.Version || rec.BundleBuild != disk.Build {
		cleanup()
		return empty, "", nil, errors.New("publisher archive does not match the installed release and original signer")
	}
	rec.Name, rec.InstalledPath = old.Name, old.InstalledPath
	return rec, path, cleanup, nil
}
