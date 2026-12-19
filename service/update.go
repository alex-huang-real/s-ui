package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/logger"
	"github.com/alireza0/s-ui/util/common"
)

const (
	releaseRepository = "alex-huang-real/s-ui"
	releaseListURL    = "https://api.github.com/repos/" + releaseRepository + "/releases"
	releasePageURL    = "https://github.com/" + releaseRepository + "/releases/tag/"
	// GitHub allows 60 unauthenticated calls an hour per IP, shared with
	// whatever else runs on the host; a release check needs nowhere near that.
	updateCheckTTL = 6 * time.Hour
	// A failed lookup is retried sooner, but not on every page load of a
	// server that cannot reach GitHub at all.
	updateRetryTTL = 30 * time.Minute
)

// How this installation can be updated, which decides what the panel offers:
// an in-place upgrade, or instructions for the operator.
const (
	UpdateSystemd = "systemd"
	UpdateDocker  = "docker"
	UpdateManual  = "manual"
)

const (
	updateAvailable   = "available"
	updateCurrent     = "current"
	updateNoRelease   = "noRelease"
	updateCheckFailed = "checkFailed"
)

// Keep this format in sync with the release channel used by s-ui.sh.
var releaseTagPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+-([A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)\.[1-9][0-9]*$`)

// Untagged installations retain their original channel.
func releaseChannel(version string) string {
	parts := releaseTagPattern.FindStringSubmatch("v" + strings.TrimPrefix(version, "v"))
	if parts == nil {
		return "subtoken"
	}
	return parts[1]
}

type UpdateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	URL       string `json:"url"`
	HasUpdate bool   `json:"hasUpdate"`
	Method    string `json:"method"`
	Status    string `json:"status"`
	tag       string
}

type UpdateService struct{}

var updateCache struct {
	sync.Mutex
	info      UpdateInfo
	checkedAt time.Time
	ttl       time.Duration
}

// CheckUpdate reports the newest published custom release and the outcome of
// the lookup. All panel sessions share the cache.
func (s *UpdateService) CheckUpdate() UpdateInfo {
	return s.checkUpdate(false)
}

func (s *UpdateService) checkUpdate(refresh bool) UpdateInfo {
	updateCache.Lock()
	defer updateCache.Unlock()
	if !refresh && !updateCache.checkedAt.IsZero() && time.Since(updateCache.checkedAt) < updateCache.ttl {
		return updateCache.info
	}

	current := config.GetVersion()
	if tag := config.GetReleaseTag(); releaseTagPattern.MatchString(tag) {
		current = strings.TrimPrefix(tag, "v")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	tag, err := fetchLatestRelease(client, releaseChannel(current))
	info := makeUpdateInfo(current, updateMethod(), tag, err)
	updateCache.ttl = updateCheckTTL
	if info.Status == updateCheckFailed || info.Status == updateNoRelease {
		updateCache.ttl = updateRetryTTL
	}
	if err != nil {
		logger.Warning("unable to check for a custom release:", err)
	}
	updateCache.info = info
	updateCache.checkedAt = time.Now()
	return info
}

func makeUpdateInfo(current, method, tag string, lookupErr error) UpdateInfo {
	info := UpdateInfo{Current: current, Method: method, Status: updateNoRelease}
	if lookupErr != nil {
		info.Status = updateCheckFailed
		return info
	}
	if !releaseTagPattern.MatchString(tag) || releaseChannel(tag) != releaseChannel(current) {
		return info
	}
	info.tag = tag
	info.Latest = strings.TrimPrefix(tag, "v")
	info.URL = releasePageURL + tag
	info.HasUpdate = isNewerVersion(info.Latest, current)
	info.Status = updateCurrent
	if info.HasUpdate {
		info.Status = updateAvailable
	}
	return info
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Draft       *bool  `json:"draft"`
	PublishedAt string `json:"published_at"`
}

func fetchLatestRelease(client *http.Client, channel string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const pageSize = 100
	var latest string
	for page := 1; ; page++ {
		url := fmt.Sprintf("%s?per_page=%d&page=%d", releaseListURL, pageSize, page)
		releases, err := fetchReleasePage(ctx, client, url)
		if err != nil {
			return "", err
		}
		for _, release := range releases {
			if release.Draft == nil || *release.Draft || release.PublishedAt == "" || !releaseTagPattern.MatchString(release.TagName) || releaseChannel(release.TagName) != channel {
				continue
			}
			if _, valid := parseVersion(release.TagName); valid && (latest == "" || isNewerVersion(release.TagName, latest)) {
				latest = release.TagName
			}
		}
		if len(releases) < pageSize {
			return latest, nil
		}
	}
}

func fetchReleasePage(ctx context.Context, client *http.Client, url string) ([]githubRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", config.GetName()+"/"+config.GetVersion())
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, common.NewErrorf("release check: unexpected status code %d", resp.StatusCode)
	}
	const maxPageSize = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxPageSize {
		return nil, common.NewError("release check: response is too large")
	}
	var releases []githubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, err
	}
	if releases == nil {
		return nil, common.NewError("release check: expected a release list")
	}
	return releases, nil
}

// isNewerVersion compares dotted numeric versions. Anything that does not
// parse is never newer, so a malformed tag cannot raise a false alert.
func isNewerVersion(latest, current string) bool {
	if strings.Contains(latest, "-") && strings.Contains(current, "-") && releaseChannel(latest) != releaseChannel(current) {
		return false
	}
	l, ok := parseVersion(latest)
	if !ok {
		return false
	}
	c, ok := parseVersion(current)
	if !ok {
		return false
	}
	for i := 0; i < len(l) || i < len(c); i++ {
		var lv, cv int
		if i < len(l) {
			lv = l[i]
		}
		if i < len(c) {
			cv = c[i]
		}
		if lv != cv {
			return lv > cv
		}
	}
	return false
}

func parseVersion(v string) ([]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil, false
	}
	if base, _, custom := strings.Cut(v, "-"); custom {
		if !releaseTagPattern.MatchString("v" + v) {
			return nil, false
		}
		v = base + v[strings.LastIndexByte(v, '.'):]
	}
	parts := strings.Split(v, ".")
	nums := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		nums[i] = n
	}
	return nums, true
}
