package antigravity

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/vaayne/dex/oar/internal/jsonx"
)

var listedCwdSafe = regexp.MustCompile(`^[A-Za-z0-9._~!$&'()*+,;=:@/%-]+$`)

func unknownResumeCwd(sessionID, reason string) error {
	return fmt.Errorf("could not verify the saved directory of session %s, so it was not resumed; this runtime resumes a session only in its saved directory (%s)", sessionID, reason)
}

func normalizeListedCwd(listed string) string {
	if !strings.Contains(listed, "%") || !strings.HasPrefix(listed, "/") || !listedCwdSafe.MatchString(listed) {
		return listed
	}
	segments := make([]string, 0, strings.Count(listed, "/")+1)
	for segment := range strings.SplitSeq(listed, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || strings.Contains(decoded, "/") || strings.ContainsRune(decoded, 0) ||
			runtime.GOOS == "windows" && strings.Contains(decoded, `\`) {
			return listed
		}
		segments = append(segments, decoded)
	}
	return strings.Join(segments, "/")
}

func listedCwdNormalizer(initialized map[string]any) func(string) string {
	version := strings.TrimSpace(jsonx.String(jsonx.Map(initialized["agentInfo"])["version"]))
	if versionPattern.MatchString(version) && semverAtLeast(version, minVersion) {
		if semverAtLeast(version, "1.5.32") {
			return func(listed string) string { return listed }
		}
		return normalizeListedCwd
	}
	return func(listed string) string {
		if normalizeListedCwd(listed) == listed {
			return listed
		}
		return ""
	}
}

func verifyResumeCwd(ctx context.Context, client *acpClient, initialized map[string]any, sessionID, cwd string, timeout time.Duration) error {
	agentCaps := jsonx.Map(initialized["agentCapabilities"])
	sessionCaps := jsonx.Map(agentCaps["sessionCapabilities"])
	if !hasCapability(sessionCaps["list"]) {
		return unknownResumeCwd(sessionID, "listing_unavailable")
	}
	normalize := listedCwdNormalizer(initialized)
	visited := map[string]bool{}
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		pageCtx, cancel := context.WithTimeout(ctx, timeout)
		raw, err := client.request(pageCtx, "session/list", params)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return err
		}
		page := jsonx.DecodeParams(raw)
		sessions, entriesOK := page["sessions"].([]any)
		if !entriesOK {
			return unknownResumeCwd(sessionID, "listing_unavailable")
		}
		valid := true
		for _, rawSession := range sessions {
			entry := jsonx.Map(rawSession)
			if entry == nil || strings.TrimSpace(jsonx.String(entry["sessionId"])) == "" {
				valid = false
				break
			}
		}
		if !valid {
			return unknownResumeCwd(sessionID, "listing_unavailable")
		}
		for _, rawSession := range sessions {
			entry := jsonx.Map(rawSession)
			if jsonx.String(entry["sessionId"]) != sessionID {
				continue
			}
			listed, ok := entry["cwd"].(string)
			if !ok || listed == "" {
				return unknownResumeCwd(sessionID, "cwd_unreported")
			}
			saved := normalize(listed)
			if saved == "" {
				return unknownResumeCwd(sessionID, "listing_unavailable")
			}
			if !sameDirectory(saved, cwd) {
				return fmt.Errorf("session %s lives in %s and this runtime resumes it only there; the resume names %s", sessionID, listed, cwd)
			}
			return nil
		}
		nextRaw, hasNext := page["nextCursor"]
		if !hasNext || nextRaw == nil {
			return unknownResumeCwd(sessionID, "not_listed")
		}
		next, ok := nextRaw.(string)
		if !ok {
			return unknownResumeCwd(sessionID, "listing_unavailable")
		}
		if next == "" {
			return unknownResumeCwd(sessionID, "not_listed")
		}
		if visited[next] {
			return unknownResumeCwd(sessionID, "listing_unavailable")
		}
		visited[next] = true
		cursor = next
	}
}
