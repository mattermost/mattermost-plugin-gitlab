// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/xanzy/go-gitlab"
)

func TestGetReplacements(t *testing.T) {
	p := NewPlugin()
	p.permalinkRegex = newPermalinkRegex("https://gitlab.com")

	tcs := []struct {
		name            string
		input           string
		numReplacements int
		replacements    []replacement
	}{
		{
			name:            "basic one link",
			input:           "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum",
			numReplacements: 1,
			replacements: []replacement{
				{
					index: 6,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						haswww: "",
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		}, {
			name:            "duplicate expansions",
			input:           "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum",
			numReplacements: 2,
			replacements: []replacement{
				{
					index: 6,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				}, {
					index: 144,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		}, {
			name:            "inside link",
			input:           "should not expand [link](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22) here",
			numReplacements: 0,
			replacements:    []replacement{},
		}, {
			name:            "one link, one expansion",
			input:           "first should not expand [link](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22) this should https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum",
			numReplacements: 1,
			replacements: []replacement{
				{
					index: 170,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		}, {
			name:            "one expansion, one link",
			input:           "first should expand https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum , this should not [link](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22)",
			numReplacements: 1,
			replacements: []replacement{
				{
					index: 20,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		}, {
			name:            "2 links",
			input:           "both should not expand- [link](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22) and [link](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22)",
			numReplacements: 0,
			replacements:    []replacement{},
		}, {
			name:            "multiple expansions",
			input:           "multiple - https://gitlab.com/golang/go/-/blob/27fc32ff01cc699e160890546816bd99d6c57823/src/debug/macho/macho.go#L13-L16 second https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
			numReplacements: 2,
			replacements: []replacement{
				{
					index: 11,
					word:  "https://gitlab.com/golang/go/-/blob/27fc32ff01cc699e160890546816bd99d6c57823/src/debug/macho/macho.go#L13-L16",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "27fc32ff01cc699e160890546816bd99d6c57823",
						haswww: "",
						line:   "L13-L16",
						path:   "src/debug/macho/macho.go",
						user:   "golang",
						repo:   "go",
					},
				}, {
					index: 128,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		}, {
			name:            "single line",
			input:           "this is a one line permalink https://gitlab.com/mattermost/mattermost-server/-/blob/4225977966cf0855c8a5e55f8a0fef702b19dc18/api4/bot.go#L16",
			numReplacements: 1,
			replacements: []replacement{
				{
					index: 29,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/4225977966cf0855c8a5e55f8a0fef702b19dc18/api4/bot.go#L16",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "4225977966cf0855c8a5e55f8a0fef702b19dc18",
						haswww: "",
						line:   "L16",
						path:   "api4/bot.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			replacements := p.getPermalinkReplacements(tc.input)
			require.Equalf(t, tc.numReplacements, len(replacements), "unexpected number of replacements for %s", tc.input)
			for i, r := range replacements {
				assert.Equalf(t, tc.replacements[i].index, r.index, "unexpected replacement index")
				assert.Equalf(t, tc.replacements[i].word, r.word, "unexpected replacement word")
				assert.Equalf(t, tc.replacements[i].permalinkData.commit, r.permalinkData.commit, "unexpected gitlab commit")
				assert.Equalf(t, tc.replacements[i].permalinkData.haswww, r.permalinkData.haswww, "unexpected gitlab www domain")
				assert.Equalf(t, tc.replacements[i].permalinkData.line, r.permalinkData.line, "unexpected line number")
				assert.Equalf(t, tc.replacements[i].permalinkData.path, r.permalinkData.path, "unexpected file path")
				assert.Equalf(t, tc.replacements[i].permalinkData.user, r.permalinkData.user, "unexpected gitlab user")
				assert.Equalf(t, tc.replacements[i].permalinkData.repo, r.permalinkData.repo, "unexpected gitlab repo")
			}
		})
	}
}

func TestMakeReplacements(t *testing.T) {
	p := NewPlugin()
	p.configuration = &configuration{
		EnableCodePreview: "privateAndPublic",
	}
	mockPluginAPI := &plugintest.API{}
	mockPluginAPI.On("LogDebug", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	mockPluginAPI.On("LogWarn", mock.Anything, mock.Anything)
	p.SetAPI(mockPluginAPI)

	tcs := []struct {
		name         string
		input        string
		output       string
		replacements []replacement
	}{
		{
			name:   "basic one link",
			input:  "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum",
			output: "start \n[mattermost/mattermost-server/app/authentication.go](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22)\n```go\ntype TokenLocation int\n\nconst (\n\tTokenLocationNotFound TokenLocation = iota\n\tTokenLocationHeader\n\tTokenLocationCookie\n\tTokenLocationQueryString\n)\n```\n lorem ipsum",
			replacements: []replacement{
				{
					index: 6,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						haswww: "",
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		},
		{
			name:   "duplicate expansions",
			input:  "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum",
			output: "start \n[mattermost/mattermost-server/app/authentication.go](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22)\n```go\ntype TokenLocation int\n\nconst (\n\tTokenLocationNotFound TokenLocation = iota\n\tTokenLocationHeader\n\tTokenLocationCookie\n\tTokenLocationQueryString\n)\n```\n lorem ipsum \n[mattermost/mattermost-server/app/authentication.go](https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22)\n```go\ntype TokenLocation int\n\nconst (\n\tTokenLocationNotFound TokenLocation = iota\n\tTokenLocationHeader\n\tTokenLocationCookie\n\tTokenLocationQueryString\n)\n```\n lorem ipsum",
			replacements: []replacement{
				{
					index: 6,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				}, {
					index: 142,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						haswww: "",
						line:   "L15-L22",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		},
		{
			name:   "bad line range",
			input:  "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L22-L15 lorem ipsum",
			output: "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L22-L15 lorem ipsum",
			replacements: []replacement{
				{
					index: 6,
					word:  "https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L22-L15",
					permalinkData: struct {
						haswww string
						commit string
						user   string
						repo   string
						path   string
						line   string
					}{
						haswww: "",
						commit: "cbb25838a61872b624ac512556d7bc932486a64c",
						line:   "L22-L15",
						path:   "app/authentication.go",
						user:   "mattermost",
						repo:   "mattermost-server",
					},
				},
			},
		},
	}
	client, closer := getClient()
	defer closer()

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			msg := p.makeReplacements(tc.input, tc.replacements, client)
			assert.Equalf(t, tc.output, msg, "mismatched output")
		})
	}
}

func TestMakeReplacementsNamespaceGate(t *testing.T) {
	input := "start https://gitlab.com/mattermost/mattermost-server/-/blob/cbb25838a61872b624ac512556d7bc932486a64c/app/authentication.go#L15-L22 lorem ipsum"

	newPlugin := func(group string) *Plugin {
		p := NewPlugin()
		p.configuration = &configuration{
			EnableCodePreview: "privateAndPublic",
			GitlabGroup:       group,
		}
		p.permalinkRegex = newPermalinkRegex("https://gitlab.com")
		mockPluginAPI := &plugintest.API{}
		mockPluginAPI.On("LogDebug", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
		mockPluginAPI.On("LogWarn", mock.Anything, mock.Anything).Maybe()
		p.SetAPI(mockPluginAPI)
		return p
	}

	client, closer := getClient()
	defer closer()

	t.Run("out-of-group project skips preview when group configured", func(t *testing.T) {
		p := newPlugin("other-group")
		replacements := p.getPermalinkReplacements(input)
		require.Len(t, replacements, 1)
		out := p.makeReplacements(input, replacements, client)
		assert.Equal(t, input, out, "out-of-group permalink must be left untouched")
	})

	t.Run("in-group project still renders preview", func(t *testing.T) {
		p := newPlugin("mattermost")
		replacements := p.getPermalinkReplacements(input)
		require.Len(t, replacements, 1)
		out := p.makeReplacements(input, replacements, client)
		assert.NotEqual(t, input, out, "in-group permalink must be expanded")
		assert.Contains(t, out, "TokenLocation")
	})

	t.Run("no group configured renders preview", func(t *testing.T) {
		p := newPlugin("")
		replacements := p.getPermalinkReplacements(input)
		require.Len(t, replacements, 1)
		out := p.makeReplacements(input, replacements, client)
		assert.NotEqual(t, input, out, "with no group configured previews must still work")
		assert.Contains(t, out, "TokenLocation")
	})
}

func TestPermalinkRegexHost(t *testing.T) {
	const blob = "/group/subgroup/repo/-/blob/main/dir/file.go#L10"

	tcs := []struct {
		name      string
		gitlabURL string
		link      string
		matches   bool
	}{
		{"gitlab.com", "https://gitlab.com", "https://gitlab.com" + blob, true},
		{"gitlab.com with www", "https://gitlab.com", "https://www.gitlab.com" + blob, true},
		{"empty URL defaults to gitlab.com", "", "https://gitlab.com" + blob, true},
		{"custom host", "https://gitlab.example.com", "https://gitlab.example.com" + blob, true},
		{"custom host with trailing slash", "https://gitlab.example.com/", "https://gitlab.example.com" + blob, true},
		{"custom host is case insensitive", "https://GitLab.Example.com", "https://gitlab.example.COM" + blob, true},
		{"custom host with port", "http://gitlab.test:8929", "http://gitlab.test:8929" + blob, true},
		{"relative URL", "https://example.com/gitlab", "https://example.com/gitlab" + blob, true},
		{"gitlab.com link on a custom host", "https://gitlab.example.com", "https://gitlab.com" + blob, false},
		{"custom host link on gitlab.com", "https://gitlab.com", "https://gitlab.example.com" + blob, false},
		{"dots in the host are literal", "https://gitlab.example.com", "https://gitlabxexample.com" + blob, false},
		{"host is not matched as a prefix", "https://gitlab.example.com", "https://gitlab.example.com.evil.com" + blob, false},
		{"different port", "http://gitlab.test:8929", "http://gitlab.test:8930" + blob, false},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPlugin()
			p.permalinkRegex = newPermalinkRegex(tc.gitlabURL)

			replacements := p.getPermalinkReplacements("see " + tc.link + " please")
			if !tc.matches {
				require.Empty(t, replacements)
				return
			}

			require.Len(t, replacements, 1)
			assert.Equal(t, tc.link, replacements[0].word)
			assert.Equal(t, "group/subgroup", replacements[0].permalinkData.user)
			assert.Equal(t, "repo", replacements[0].permalinkData.repo)
			assert.Equal(t, "main", replacements[0].permalinkData.commit)
			assert.Equal(t, "dir/file.go", replacements[0].permalinkData.path)
			assert.Equal(t, "L10", replacements[0].permalinkData.line)
		})
	}

	t.Run("invalid URL matches nothing", func(t *testing.T) {
		p := NewPlugin()
		p.permalinkRegex = newPermalinkRegex("gitlab.example.com")
		require.Empty(t, p.getPermalinkReplacements("https://gitlab.example.com"+blob))
	})
}

func TestPermalinkRegexFollowsEffectiveInstance(t *testing.T) {
	const (
		first  = "https://gitlab.first.com/group/repo/-/blob/main/file.go#L1"
		second = "https://gitlab.second.com/group/repo/-/blob/main/file.go#L1"
	)

	newConfig := func(gitlabURL string) *configuration {
		return &configuration{
			GitlabURL:               gitlabURL,
			GitlabOAuthClientID:     "client-id",
			GitlabOAuthClientSecret: "client-secret",
		}
	}

	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
	api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Maybe()

	p := NewPlugin()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)
	require.Empty(t, p.getPermalinkReplacements(first), "nothing matches before an instance is resolved")

	p.setConfiguration(newConfig("https://gitlab.first.com"), nil)
	require.NoError(t, p.refreshGitlabClient())
	require.Len(t, p.getPermalinkReplacements(first), 1)
	require.Empty(t, p.getPermalinkReplacements(second))

	p.setConfiguration(newConfig("https://gitlab.second.com"), nil)
	require.NoError(t, p.refreshGitlabClient())
	require.Empty(t, p.getPermalinkReplacements(first))
	require.Len(t, p.getPermalinkReplacements(second), 1)
}

func TestPublicOnlyPreviewVisibility(t *testing.T) {
	const input = "https://gitlab.example.com/group/repo/-/blob/main/file.go#L1"

	for visibility, expanded := range map[gitlab.VisibilityValue]bool{
		gitlab.PublicVisibility:   true,
		gitlab.InternalVisibility: false,
		gitlab.PrivateVisibility:  false,
	} {
		t.Run(string(visibility), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/repository/files/") {
					_, _ = fmt.Fprintf(w, `{"content": %q}`, base64.StdEncoding.EncodeToString([]byte("package main\n")))
					return
				}
				_, _ = fmt.Fprintf(w, `{"visibility": %q}`, visibility)
			}))
			defer server.Close()
			client, err := gitlab.NewOAuthClient("", gitlab.WithBaseURL(server.URL))
			require.NoError(t, err)

			p := NewPlugin()
			p.configuration = &configuration{EnableCodePreview: "public"}
			p.permalinkRegex = newPermalinkRegex("https://gitlab.example.com")

			out := p.makeReplacements(input, p.getPermalinkReplacements(input), client)
			if expanded {
				assert.Contains(t, out, "package main")
			} else {
				assert.Equal(t, input, out)
			}
		})
	}
}

const (
	baseURLPath    = "/api/v4"
	requestURLPath = "/api/v4/projects/mattermost/mattermost-server/repository/files/app/authentication.go"
)

func getClient() (*gitlab.Client, func()) {
	apiHandler := http.NewServeMux()
	apiHandler.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == requestURLPath {
			_, _ = fmt.Fprintln(w, `{
				"file_name": "authentication.go",
				"file_path": "app/authentication.go",
				"size": 7950,
				"encoding": "base64",
				"content": "Ly8gQ29weXJpZ2h0IChjKSAyMDE2LXByZXNlbnQgTWF0dGVybW9zdCwgSW5j\nLiBBbGwgUmlnaHRzIFJlc2VydmVkLgovLyBTZWUgTGljZW5zZS50eHQgZm9y\nIGxpY2Vuc2UgaW5mb3JtYXRpb24uCgpwYWNrYWdlIGFwcAoKaW1wb3J0ICgK\nCSJuZXQvaHR0cCIKCSJzdHJpbmdzIgoKCSJnaXRodWIuY29tL21hdHRlcm1v\nc3QvbWF0dGVybW9zdC1zZXJ2ZXIvbW9kZWwiCgkiZ2l0aHViLmNvbS9tYXR0\nZXJtb3N0L21hdHRlcm1vc3Qtc2VydmVyL3NlcnZpY2VzL21mYSIKCSJnaXRo\ndWIuY29tL21hdHRlcm1vc3QvbWF0dGVybW9zdC1zZXJ2ZXIvdXRpbHMiCikK\nCnR5cGUgVG9rZW5Mb2NhdGlvbiBpbnQKCmNvbnN0ICgKCVRva2VuTG9jYXRp\nb25Ob3RGb3VuZCBUb2tlbkxvY2F0aW9uID0gaW90YQoJVG9rZW5Mb2NhdGlv\nbkhlYWRlcgoJVG9rZW5Mb2NhdGlvbkNvb2tpZQoJVG9rZW5Mb2NhdGlvblF1\nZXJ5U3RyaW5nCikKCmZ1bmMgKHRsIFRva2VuTG9jYXRpb24pIFN0cmluZygp\nIHN0cmluZyB7Cglzd2l0Y2ggdGwgewoJY2FzZSBUb2tlbkxvY2F0aW9uTm90\nRm91bmQ6CgkJcmV0dXJuICJOb3QgRm91bmQiCgljYXNlIFRva2VuTG9jYXRp\nb25IZWFkZXI6CgkJcmV0dXJuICJIZWFkZXIiCgljYXNlIFRva2VuTG9jYXRp\nb25Db29raWU6CgkJcmV0dXJuICJDb29raWUiCgljYXNlIFRva2VuTG9jYXRp\nb25RdWVyeVN0cmluZzoKCQlyZXR1cm4gIlF1ZXJ5U3RyaW5nIgoJZGVmYXVs\ndDoKCQlyZXR1cm4gIlVua25vd24iCgl9Cn0KCmZ1bmMgKGEgKkFwcCkgSXNQ\nYXNzd29yZFZhbGlkKHBhc3N3b3JkIHN0cmluZykgKm1vZGVsLkFwcEVycm9y\nIHsKCglpZiAqYS5Db25maWcoKS5TZXJ2aWNlU2V0dGluZ3MuRW5hYmxlRGV2\nZWxvcGVyIHsKCQlyZXR1cm4gbmlsCgl9CgoJcmV0dXJuIHV0aWxzLklzUGFz\nc3dvcmRWYWxpZFdpdGhTZXR0aW5ncyhwYXNzd29yZCwgJmEuQ29uZmlnKCku\nUGFzc3dvcmRTZXR0aW5ncykKfQoKZnVuYyAoYSAqQXBwKSBDaGVja1Bhc3N3\nb3JkQW5kQWxsQ3JpdGVyaWEodXNlciAqbW9kZWwuVXNlciwgcGFzc3dvcmQg\nc3RyaW5nLCBtZmFUb2tlbiBzdHJpbmcpICptb2RlbC5BcHBFcnJvciB7Cglp\nZiBlcnIgOj0gYS5DaGVja1VzZXJQcmVmbGlnaHRBdXRoZW50aWNhdGlvbkNy\naXRlcmlhKHVzZXIsIG1mYVRva2VuKTsgZXJyICE9IG5pbCB7CgkJcmV0dXJu\nIGVycgoJfQoKCWlmIGVyciA6PSBhLmNoZWNrVXNlclBhc3N3b3JkKHVzZXIs\nIHBhc3N3b3JkKTsgZXJyICE9IG5pbCB7CgkJaWYgcGFzc0VyciA6PSBhLlNy\ndi5TdG9yZS5Vc2VyKCkuVXBkYXRlRmFpbGVkUGFzc3dvcmRBdHRlbXB0cyh1\nc2VyLklkLCB1c2VyLkZhaWxlZEF0dGVtcHRzKzEpOyBwYXNzRXJyICE9IG5p\nbCB7CgkJCXJldHVybiBwYXNzRXJyCgkJfQoJCXJldHVybiBlcnIKCX0KCglp\nZiBlcnIgOj0gYS5DaGVja1VzZXJNZmEodXNlciwgbWZhVG9rZW4pOyBlcnIg\nIT0gbmlsIHsKCQkvLyBJZiB0aGUgbWZhVG9rZW4gaXMgbm90IHNldCwgd2Ug\nYXNzdW1lIHRoZSBjbGllbnQgdXNlZCB0aGlzIGFzIGEgcHJlLWZsaWdodCBy\nZXF1ZXN0IHRvIHF1ZXJ5IHRoZSBzZXJ2ZXIKCQkvLyBhYm91dCB0aGUgTUZB\nIHN0YXRlIG9mIHRoZSB1c2VyIGluIHF1ZXN0aW9uCgkJaWYgbWZhVG9rZW4g\nIT0gIiIgewoJCQlpZiBwYXNzRXJyIDo9IGEuU3J2LlN0b3JlLlVzZXIoKS5V\ncGRhdGVGYWlsZWRQYXNzd29yZEF0dGVtcHRzKHVzZXIuSWQsIHVzZXIuRmFp\nbGVkQXR0ZW1wdHMrMSk7IHBhc3NFcnIgIT0gbmlsIHsKCQkJCXJldHVybiBw\nYXNzRXJyCgkJCX0KCQl9CgkJcmV0dXJuIGVycgoJfQoKCWlmIHBhc3NFcnIg\nOj0gYS5TcnYuU3RvcmUuVXNlcigpLlVwZGF0ZUZhaWxlZFBhc3N3b3JkQXR0\nZW1wdHModXNlci5JZCwgMCk7IHBhc3NFcnIgIT0gbmlsIHsKCQlyZXR1cm4g\ncGFzc0VycgoJfQoKCWlmIGVyciA6PSBhLkNoZWNrVXNlclBvc3RmbGlnaHRB\ndXRoZW50aWNhdGlvbkNyaXRlcmlhKHVzZXIpOyBlcnIgIT0gbmlsIHsKCQly\nZXR1cm4gZXJyCgl9CgoJcmV0dXJuIG5pbAp9CgovLyBUaGlzIHRvIGJlIHVz\nZWQgZm9yIHBsYWNlcyB3ZSBjaGVjayB0aGUgdXNlcnMgcGFzc3dvcmQgd2hl\nbiB0aGV5IGFyZSBhbHJlYWR5IGxvZ2dlZCBpbgpmdW5jIChhICpBcHApIERv\ndWJsZUNoZWNrUGFzc3dvcmQodXNlciAqbW9kZWwuVXNlciwgcGFzc3dvcmQg\nc3RyaW5nKSAqbW9kZWwuQXBwRXJyb3IgewoJaWYgZXJyIDo9IGNoZWNrVXNl\nckxvZ2luQXR0ZW1wdHModXNlciwgKmEuQ29uZmlnKCkuU2VydmljZVNldHRp\nbmdzLk1heGltdW1Mb2dpbkF0dGVtcHRzKTsgZXJyICE9IG5pbCB7CgkJcmV0\ndXJuIGVycgoJfQoKCWlmIGVyciA6PSBhLmNoZWNrVXNlclBhc3N3b3JkKHVz\nZXIsIHBhc3N3b3JkKTsgZXJyICE9IG5pbCB7CgkJaWYgcGFzc0VyciA6PSBh\nLlNydi5TdG9yZS5Vc2VyKCkuVXBkYXRlRmFpbGVkUGFzc3dvcmRBdHRlbXB0\ncyh1c2VyLklkLCB1c2VyLkZhaWxlZEF0dGVtcHRzKzEpOyBwYXNzRXJyICE9\nIG5pbCB7CgkJCXJldHVybiBwYXNzRXJyCgkJfQoJCXJldHVybiBlcnIKCX0K\nCglpZiBwYXNzRXJyIDo9IGEuU3J2LlN0b3JlLlVzZXIoKS5VcGRhdGVGYWls\nZWRQYXNzd29yZEF0dGVtcHRzKHVzZXIuSWQsIDApOyBwYXNzRXJyICE9IG5p\nbCB7CgkJcmV0dXJuIHBhc3NFcnIKCX0KCglyZXR1cm4gbmlsCn0KCmZ1bmMg\n",
				"content_sha256": "c5c4ebf9077d04306ce8eca1e451421e4df7ca3c"
			}`)
		}
	})

	// server is a test HTTP server used to provide mock API responses.
	server := httptest.NewServer(apiHandler)

	// client is the GitLab client being tested and is
	// configured to use test server.
	url, _ := url.Parse(server.URL + baseURLPath + "/")
	client, _ := gitlab.NewOAuthClient("", gitlab.WithBaseURL(url.String()))

	return client, server.Close
}
