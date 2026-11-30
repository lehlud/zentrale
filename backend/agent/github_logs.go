package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/lklehnert/zentrale/netguard"
)

const (
	maxGitHubLogBytes     = 16 * 1024 * 1024
	maxGitHubExcerptBytes = 8 * 1024
)

var githubLogHTTP = netguard.HTTPClient(false)
var githubJobLogPath = regexp.MustCompile(`^/repos/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/actions/jobs/[1-9][0-9]*(/steps/[1-9][0-9]*)?/logs$`)

type githubLogOptions struct {
	startLine    int
	lines        int
	search       string
	contextLines int
}

func isGitHubJobLogPath(route string) bool {
	return githubJobLogPath.MatchString(route) && path.Clean(route) == route
}

func parseGitHubLogOptions(args map[string]any) (githubLogOptions, error) {
	var options githubLogOptions
	var err error
	if options.startLine, err = outputInteger(args, "startLine", 1, 1, maxGitHubLogBytes+1); err != nil {
		return options, err
	}
	if options.lines, err = outputInteger(args, "lines", 30, 1, 100); err != nil {
		return options, err
	}
	if options.contextLines, err = outputInteger(args, "contextLines", 3, 0, 12); err != nil {
		return options, err
	}
	if value, exists := args["search"]; exists {
		var ok bool
		options.search, ok = value.(string)
		if !ok || len(options.search) > 256 || strings.ContainsAny(options.search, "\r\n") {
			return options, errors.New("GitHub log search must be a single line of up to 256 bytes")
		}
	}
	return options, nil
}

func downloadGitHubLog(ctx context.Context, client *http.Client, location string, options githubLogOptions) (map[string]any, error) {
	target, err := url.Parse(location)
	if err != nil || target.Scheme != "https" || target.User != nil || target.Fragment != "" ||
		(target.Port() != "" && target.Port() != "443") {
		return nil, errors.New("invalid GitHub log download URL")
	}
	host := strings.ToLower(target.Hostname())
	if !strings.HasSuffix(host, ".actions.githubusercontent.com") && !strings.HasSuffix(host, ".blob.core.windows.net") {
		return nil, errors.New("GitHub log download host is not supported")
	}

	// The short-lived URL already authorizes the download. Start a separate
	// request so the API token, browser cookies and referer stay out of it.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("invalid GitHub log download request")
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Transport errors can contain the signed URL.
		return nil, errors.New("GitHub log download failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub log download returned HTTP %d", response.StatusCode)
	}
	return readGitHubLog(response.Body, options)
}

func readGitHubLog(reader io.Reader, options githubLogOptions) (map[string]any, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxGitHubLogBytes+1))
	if err != nil {
		return nil, errors.New("GitHub log could not be read")
	}
	result := map[string]any{
		"status": http.StatusOK, "body": "", "downloadTruncated": len(data) > maxGitHubLogBytes,
	}
	log := string(data[:min(len(data), maxGitHubLogBytes)])
	start, count := options.startLine, options.lines
	matchLine := 0
	if options.search != "" {
		lineNumber := 0
		for line := range strings.Lines(log) {
			lineNumber++
			if lineNumber >= start && strings.Contains(line, options.search) {
				matchLine = lineNumber
				break
			}
		}
		result["matchLine"] = matchLine
		if matchLine == 0 {
			return result, nil
		}
		start = max(1, matchLine-options.contextLines)
		count = matchLine - start + 1 + options.contextLines
	}

	var excerpt strings.Builder
	lineNumber, last := 0, 0
	lineLimit := maxGitHubExcerptBytes/count - 1
	for line := range strings.Lines(log) {
		lineNumber++
		if lineNumber < start {
			continue
		}
		if lineNumber >= start+count {
			result["nextLine"] = lineNumber
			break
		}
		line = strings.TrimRight(line, "\r\n")
		if len(line) > lineLimit {
			result["linesTruncated"] = true
			if lineNumber == matchLine {
				// A match near the end of a minified line must remain visible.
				offset := max(0, strings.Index(line, options.search)-(lineLimit-len(options.search))/2)
				for offset > 0 && !utf8.RuneStart(line[offset]) {
					offset--
				}
				line = line[offset:]
			}
			line, _ = splitTranscript(line, lineLimit)
		}
		excerpt.WriteString(strings.ToValidUTF8(line, "?"))
		excerpt.WriteByte('\n')
		last = lineNumber
	}
	if last > 0 {
		result["startLine"], result["endLine"] = start, last
		result["body"] = excerpt.String()
	}
	return result, nil
}
