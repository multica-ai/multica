package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ReleaseChannel selects which published build an update installs.
type ReleaseChannel string

const (
	// ReleaseChannelStable installs the latest published stable release.
	ReleaseChannelStable ReleaseChannel = "stable"
	// ReleaseChannelCandidate installs the latest published pre-release
	// (candidate) build. A candidate exists so a fix can be exercised on a
	// real machine before it ships in a stable release.
	ReleaseChannelCandidate ReleaseChannel = "candidate"
)

// defaultReleaseRepo is the GitHub repository the update path reads releases
// from when no override is configured.
const defaultReleaseRepo = "multica-ai/multica"

// MULTICA_RELEASE_REPO points at the GitHub repository ("owner/name") the
// update path reads releases from, so a deployment that publishes its own CLI
// builds can install those instead of the upstream releases.
const releaseRepoEnv = "MULTICA_RELEASE_REPO"

// candidateReleaseListLimit is how many releases the candidate channel reads
// while looking for the newest pre-release. GitHub returns releases newest
// first, so a small page is enough to find the latest candidate.
const candidateReleaseListLimit = 30

// releaseRepoPattern matches an "owner/name" repository. The value ends up in
// a request path, so anything else is ignored rather than reshaped into a
// different URL.
var releaseRepoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// ParseReleaseChannel maps a user-supplied channel name to a known channel.
// An empty name means the stable channel.
func ParseReleaseChannel(value string) (ReleaseChannel, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", string(ReleaseChannelStable):
		return ReleaseChannelStable, nil
	case string(ReleaseChannelCandidate):
		return ReleaseChannelCandidate, nil
	default:
		return "", fmt.Errorf("unknown release channel %q (want %q or %q)", value, ReleaseChannelStable, ReleaseChannelCandidate)
	}
}

// releaseRepo returns the configured "owner/name" repository, or the default
// when the variable is unset or malformed.
func releaseRepo() string {
	value := strings.Trim(strings.TrimSpace(os.Getenv(releaseRepoEnv)), "/")
	if !releaseRepoPattern.MatchString(value) {
		return defaultReleaseRepo
	}
	return value
}

// FetchLatestReleaseInChannel returns the newest release published for the
// channel. The stable channel is GitHub's "latest" release, which excludes
// pre-releases and drafts; the candidate channel is the newest pre-release.
func FetchLatestReleaseInChannel(channel ReleaseChannel) (*GitHubRelease, error) {
	switch channel {
	case ReleaseChannelStable:
		return FetchLatestRelease()
	case ReleaseChannelCandidate:
		releases, err := fetchReleases(candidateReleaseListLimit)
		if err != nil {
			return nil, err
		}
		for i := range releases {
			if releases[i].Draft || !releases[i].Prerelease {
				continue
			}
			return &releases[i], nil
		}
		return nil, fmt.Errorf("no candidate build published in %s", releaseRepo())
	default:
		return nil, fmt.Errorf("unknown release channel %q", channel)
	}
}

// ResolveUpdateTarget returns the release tag an update installs. An
// explicit version always wins; otherwise the channel decides which published
// build to install.
func ResolveUpdateTarget(channel ReleaseChannel, targetVersion string) (string, error) {
	if version := strings.TrimSpace(targetVersion); version != "" {
		return normalizeReleaseTag(version), nil
	}
	release, err := FetchLatestReleaseInChannel(channel)
	if err != nil {
		return "", err
	}
	return release.TagName, nil
}

// fetchReleases lists the repository's releases, newest first.
func fetchReleases(limit int) ([]GitHubRelease, error) {
	if limit <= 0 {
		limit = candidateReleaseListLimit
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: DefaultTransport()}
	endpoint := releaseAPIBaseURL() + "/repos/" + releaseRepo() + "/releases?per_page=" + strconv.Itoa(limit)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release API returned %d", resp.StatusCode)
	}

	var releases []GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, err
	}
	return releases, nil
}
