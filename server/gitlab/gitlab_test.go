// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	internGitlab "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"
)

func TestGitlabURL(t *testing.T) {
	t.Run("returns the URL the client was built for", func(t *testing.T) {
		assert.Equal(t, "https://gitlab.example.com", New("https://gitlab.example.com", "", nil).GitlabURL())
	})

	t.Run("defaults to gitlab.com", func(t *testing.T) {
		assert.Equal(t, Gitlabdotcom, New("", "", nil).GitlabURL())
	})
}

func TestGetGroupLabelsSearch(t *testing.T) {
	t.Run("passes search query parameter when search is non-empty", func(t *testing.T) {
		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":1,"name":"bug"}]`))
		}))
		defer srv.Close()

		client := New(srv.URL, "", func(string) error { return nil })
		labels, err := client.GetGroupLabels(context.Background(), &UserInfo{}, "my-group", "bug", &oauth2.Token{AccessToken: "tok"})
		require.NoError(t, err)
		require.Len(t, labels, 1)
		assert.Equal(t, "bug", labels[0].Name)
		assert.Contains(t, gotQuery, "search=bug")
	})

	t.Run("omits search query parameter when search is empty", func(t *testing.T) {
		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":1,"name":"bug"}]`))
		}))
		defer srv.Close()

		client := New(srv.URL, "", func(string) error { return nil })
		labels, err := client.GetGroupLabels(context.Background(), &UserInfo{}, "my-group", "", &oauth2.Token{AccessToken: "tok"})
		require.NoError(t, err)
		require.Len(t, labels, 1)
		assert.NotContains(t, gotQuery, "search=")
	})
}

func TestGroupAccessLevel(t *testing.T) {
	user := &UserInfo{GitlabUserID: 7}
	token := &oauth2.Token{AccessToken: "token"}

	t.Run("reporter includes inherited membership", func(t *testing.T) {
		client, gotPath := groupAccessTestClient(t, http.StatusOK, internGitlab.ReporterPermissions)
		level, err := client.GroupAccessLevel(t.Context(), user, token, "top/sub")
		require.NoError(t, err)
		assert.Equal(t, internGitlab.ReporterPermissions, level)
		assert.Contains(t, gotPath(), "/members/all/7")
	})

	t.Run("guest is returned for the caller to reject", func(t *testing.T) {
		client, _ := groupAccessTestClient(t, http.StatusOK, internGitlab.GuestPermissions)
		level, err := client.GroupAccessLevel(t.Context(), user, token, "top/sub")
		require.NoError(t, err)
		assert.Equal(t, internGitlab.GuestPermissions, level)
	})

	t.Run("a non-member is not found", func(t *testing.T) {
		client, _ := groupAccessTestClient(t, http.StatusNotFound, 0)
		_, err := client.GroupAccessLevel(t.Context(), user, token, "top/sub")
		assert.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("a missing gitlab user is rejected before the request", func(t *testing.T) {
		client, gotPath := groupAccessTestClient(t, http.StatusOK, internGitlab.OwnerPermissions)
		_, err := client.GroupAccessLevel(t.Context(), &UserInfo{}, token, "top/sub")
		require.Error(t, err)
		assert.Empty(t, gotPath())
	})
}

func groupAccessTestClient(t *testing.T, status int, level internGitlab.AccessLevelValue) (Gitlab, func() string) {
	t.Helper()
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			if _, err := fmt.Fprintf(w, `{"id":7,"access_level":%d}`, level); err != nil {
				t.Errorf("write member response: %v", err)
			}
		}
	}))
	t.Cleanup(server.Close)
	return New(server.URL, "", nil), func() string { return path }
}
