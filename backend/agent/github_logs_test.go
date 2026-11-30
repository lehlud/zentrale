package agent

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

type githubTestTransport func(*http.Request) (*http.Response, error)

func (transport githubTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestGitHubActionLogsDownloadWithoutForwardingAuthentication(t *testing.T) {
	for _, route := range []string{
		"/repos/owner/project/actions/jobs/42/logs",
		"/repos/owner/project/actions/jobs/42/steps/7/logs",
	} {
		t.Run(route, func(t *testing.T) {
			const location = "https://productionresultssa1.blob.core.windows.net/logs/job.txt?sig=test-signature"
			api := *githubAPIHTTP
			api.Transport = githubTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "api.github.com" || req.URL.Path != route ||
					req.Header.Get("Authorization") != "Bearer test-token" {
					t.Fatalf("unexpected GitHub API request: %s %s", req.Method, req.URL.Path)
				}
				return &http.Response{
					StatusCode: http.StatusFound, Header: http.Header{"Location": {location}},
					Body: io.NopCloser(strings.NewReader("")),
				}, nil
			})
			calls := 0
			downloads := *githubLogHTTP
			downloads.Transport = githubTestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != location || req.Method != http.MethodGet || len(req.Header) != 0 {
					t.Fatal("download request changed the URL or exposed headers")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("Error: old failure\nchecks passed\nRunning browser fixtures\nError: hook failed\nfixture stopped\ncleanup\n")),
				}, nil
			})

			result, err := requestGitHub(t.Context(), &api, &downloads, "test-token", map[string]any{
				"method": "GET", "path": route, "startLine": 3, "search": "Error:", "contextLines": 1,
			})
			if err != nil || calls != 1 || result["status"] != http.StatusOK || result["matchLine"] != 4 ||
				result["body"] != "Running browser fixtures\nError: hook failed\nfixture stopped\n" ||
				result["nextLine"] != 6 || strings.Contains(JSON(result), "test-signature") {
				t.Fatalf("unexpected GitHub log excerpt: %v, %v", result, err)
			}
		})
	}
}

func TestGitHubActionLogsRejectUntrustedRedirectsAndRedactDownloadErrors(t *testing.T) {
	blocked := *githubLogHTTP
	blocked.Transport = githubTestTransport(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("contacted unsupported download host: %s", req.URL.Host)
		return nil, errors.New("unexpected request")
	})
	for _, location := range []string{
		"", "//productionresultssa1.blob.core.windows.net/log", "http://productionresultssa1.blob.core.windows.net/log",
		"https://productionresultssa1.blob.core.windows.net.evil.example/log", "https://127.0.0.1/log",
		"https://storage.blob.core.windows.net:8443/log", "https://user@storage.blob.core.windows.net/log",
	} {
		if _, err := downloadGitHubLog(t.Context(), &blocked, location, githubLogOptions{}); err == nil {
			t.Fatalf("accepted an unsupported redirect: %s", location)
		}
	}

	const signature = "secret-signature"
	client := *githubLogHTTP
	client.Transport = githubTestTransport(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("request failed: " + req.URL.String())
	})
	_, err := downloadGitHubLog(t.Context(), &client, "https://storage.blob.core.windows.net/log?sig="+signature, githubLogOptions{})
	if err == nil || strings.Contains(err.Error(), signature) {
		t.Fatalf("download error exposed the signed URL: %v", err)
	}
}

func TestGitHubActionLogsKeepOtherRedirectsAndBoundTheExcerpt(t *testing.T) {
	api := *githubAPIHTTP
	api.Transport = githubTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://storage.blob.core.windows.net/archive"}},
			Body: io.NopCloser(strings.NewReader("")),
		}, nil
	})
	result, err := requestGitHub(t.Context(), &api, nil, "test-token", map[string]any{
		"method": "GET", "path": "/repos/owner/project/actions/runs/42/logs",
	})
	if err != nil || result["status"] != http.StatusFound {
		t.Fatalf("unrelated redirects changed: %v, %v", result, err)
	}

	const marker = "fixture failure"
	longLine := strings.Repeat("ä", maxGitHubExcerptBytes) + marker + strings.Repeat("ä", maxGitHubExcerptBytes)
	log := strings.Repeat("context\n", 25) + longLine + "\n" + strings.Repeat("more\n", 25)
	result, err = readGitHubLog(strings.NewReader(log), githubLogOptions{startLine: 1, search: marker, contextLines: 12})
	excerpt, _ := result["body"].(string)
	if err != nil || result["matchLine"] != 26 || result["linesTruncated"] != true ||
		len(excerpt) > maxGitHubExcerptBytes || !utf8.ValidString(excerpt) || !strings.Contains(excerpt, marker) {
		t.Fatalf("excerpt lost the match or exceeded its budget: size=%d, error=%v", len(excerpt), err)
	}

	result, err = readGitHubLog(strings.NewReader(strings.Repeat("x", maxGitHubLogBytes+1)), githubLogOptions{startLine: 1, lines: 1})
	if err != nil || result["downloadTruncated"] != true || len(result["body"].(string)) > maxGitHubExcerptBytes {
		t.Fatal("oversized log was not bounded", err)
	}
}
