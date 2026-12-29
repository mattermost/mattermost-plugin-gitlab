// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	gitLabAPI "github.com/xanzy/go-gitlab"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	mocks "github.com/mattermost/mattermost-plugin-gitlab/server/gitlab/mocks"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

type subscribeCommandTest struct {
	testName       string
	parameters     []string
	want           string
	webhookInfo    []*gitlab.WebhookInfo
	mattermostURL  string
	noAccess       bool
	projectHookErr error
	getProjectErr  error
	mockGitlab     bool
	// groupOnly resolves the namespace to a group rather than a project.
	groupOnly bool
	// userOnly resolves the namespace to a personal user namespace.
	userOnly bool
	// switchInstanceOnResolve simulates a concurrent instance change occurring during resolution before the write.
	switchInstanceOnResolve bool
	// assertLockHeldOnKVSet verifies effectiveLock is held during KVSet and blocks concurrent instance switch.
	assertLockHeldOnKVSet bool
	// getGroupErr is returned by GetGroup, simulating no access to the group.
	getGroupErr error
	// publicProjectNoMembership resolves to a public project with no membership,
	// which is what GitLab reports for a non-member.
	publicProjectNoMembership bool
	labels                    []*gitLabAPI.Label
	groupLabels               []*gitLabAPI.GroupLabel
	getLabelsErr              error
	rejectsWithoutWrite       bool
	expectHookLookup          bool
	// notifySettingOff leaves Enable Notify Posts off for a command that names notify.
	notifySettingOff bool
	// channelType overrides the open channel used for the subscription. Empty means open.
	channelType model.ChannelType
}

const (
	subscribeSuccessMessage = "Successfully subscribed to group/project.\nA Webhook is needed, run ```/gitlab webhook add group/project``` to create one now."
	testGitlabInstanceURL   = "https://gitlab.example.com"
	testGitlabToken         = `{"access_token":"6328a1014b19f741489b48cdc4291d93aa2957b0cea67335a34dcdadaf212139","token_type":"Bearer","refresh_token":"e6453b621e8979214c9f8a1b0e1e39723df8af11cef5e0d613a2cb2e39bdfeb7","expiry":"3022-10-23T15:14:43.623638795-05:00","instance_url":"https://gitlab.example.com"}`
	testEncryptionKey       = `shD-LC2DElnQzUO50cbvlOvjsNnzfEbk`
)

var subscribeCommandTests = []subscribeCommandTest{
	{
		testName:   "No Subscriptions",
		parameters: []string{"list"},
		want:       "Currently there are no subscriptions in this channel",
	},
	{
		testName:   "No Subcommand",
		parameters: []string{},
		want:       invalidSubscribeSubCommand,
	},
	{
		testName:      "No Repository permissions",
		parameters:    []string{"add", "group/project"},
		mockGitlab:    true,
		want:          "You don't have the permissions to create subscriptions for this project.",
		webhookInfo:   []*gitlab.WebhookInfo{{URL: "example.com/somewebhookURL"}},
		noAccess:      true,
		mattermostURL: "example.com",
		getProjectErr: errors.New("unable to get project"),
	},
	{
		testName:      "Guest permissions only",
		parameters:    []string{"add", "group/project"},
		mockGitlab:    true,
		want:          "You don't have the permissions to create subscriptions for this project.",
		webhookInfo:   []*gitlab.WebhookInfo{{URL: "example.com/somewebhookURL"}},
		noAccess:      true,
		mattermostURL: "example.com",
	},
	{
		testName:         "Hook Found",
		parameters:       []string{"add", "group/project"},
		mockGitlab:       true,
		want:             "Successfully subscribed to group/project.",
		webhookInfo:      []*gitlab.WebhookInfo{{URL: "example.com/somewebhookURL"}},
		mattermostURL:    "example.com",
		expectHookLookup: true,
	},
	{
		testName:         "No webhooks",
		parameters:       []string{"add", "group/project"},
		mattermostURL:    "example.com",
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		mockGitlab:       true,
		want:             subscribeSuccessMessage,
		expectHookLookup: true,
	},
	{
		testName:         "Multiple un-matching hooks",
		parameters:       []string{"add", "group/project"},
		mattermostURL:    "example.com",
		mockGitlab:       true,
		webhookInfo:      []*gitlab.WebhookInfo{{URL: "www.anotherhook.io/wrong"}, {URL: "www.213210948239324.edu/notgood"}},
		want:             subscribeSuccessMessage,
		expectHookLookup: true,
	},
	{
		testName:         "Error getting webhooks",
		parameters:       []string{"add", "group"},
		mattermostURL:    "example.com",
		mockGitlab:       true,
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		want:             "Successfully subscribed to group.\nA Webhook is needed, run ```/gitlab webhook add group``` to create one now.\n**Note:** We are unable to determine the webhook status for this project. Please contact your project administrator",
		projectHookErr:   errors.New("unable to get project hooks"),
		expectHookLookup: true,
	},
	{
		testName:   "Missing Organization/Repository",
		parameters: []string{"add"},
		want:       missingOrgOrRepoFromSubscribeCommand,
	},

	{
		testName:   "Additional Features Provided",
		parameters: []string{"add", "group/project", "merges", "tag"},
		mockGitlab: true,
		noAccess:   true,
		want:       "You don't have the permissions to create subscriptions for this project.",
	},

	{
		testName:   "Delete Missing Repository",
		parameters: []string{"delete"},
		want:       specifyRepositoryMessage,
	},
	{
		testName:   "Error Deleting Subscription",
		parameters: []string{"delete", ""},
		want:       "Encountered an error trying to unsubscribe. Please try again.",
	},
	{
		testName:   "Invalid Subcommand",
		parameters: []string{"unknown"},
		want:       invalidSubscribeSubCommand,
	},
	{
		testName:   "Subscriptions help",
		parameters: []string{"help"},
		want:       subscriptionHelpText(),
	},
	{
		testName:   "Subscriptions help notify",
		parameters: []string{"help", "notify"},
		want:       subscriptionExamplesText(true),
	},
	{
		testName:   "Subscriptions examples",
		parameters: []string{"examples"},
		want:       subscriptionExamplesText(false),
	},
	{
		testName:   "Subscriptions add examples",
		parameters: []string{"add", "examples"},
		want:       subscriptionExamplesText(false),
	},
	{
		testName:   "Subscriptions add help notify",
		parameters: []string{"add", "help", "notify"},
		want:       subscriptionExamplesText(true),
	},
	{
		testName:      "Group confidential_issues subscription denied without group access",
		parameters:    []string{"add", "group", "confidential_issues"},
		mockGitlab:    true,
		want:          "You don't have the permissions to subscribe to confidential issues for this group.",
		mattermostURL: "example.com",
		groupOnly:     true,
		getGroupErr:   errors.New("403 Forbidden"),
	},
	{
		testName:         "Group confidential_issues subscription allowed with group access",
		parameters:       []string{"add", "group", "confidential_issues"},
		mockGitlab:       true,
		want:             "Successfully subscribed to group.\nA Webhook is needed, run ```/gitlab webhook add group``` to create one now.",
		mattermostURL:    "example.com",
		groupOnly:        true,
		expectHookLookup: true,
	},
	{
		testName:         "Group subscription without confidential_issues skips the group access check",
		parameters:       []string{"add", "group", "issues"},
		mockGitlab:       true,
		want:             "Successfully subscribed to group.\nA Webhook is needed, run ```/gitlab webhook add group``` to create one now.",
		mattermostURL:    "example.com",
		groupOnly:        true,
		expectHookLookup: true,
		// GetGroup is not mocked here, so gomock fails the test if it is called.
	},
	{
		testName:            "Notify subscribe is rejected when the setting is off",
		parameters:          []string{"add", "group/project", "notify"},
		want:                notifyDisabledMessage,
		notifySettingOff:    true,
		rejectsWithoutWrite: true,
	},
	{
		testName:            "Notify subscribe is rejected in a direct message",
		parameters:          []string{"add", "group/project", "notify"},
		want:                notifyChannelMessage,
		channelType:         model.ChannelTypeDirect,
		rejectsWithoutWrite: true,
	},
	{
		testName:            "Notify subscribe is rejected in a group message",
		parameters:          []string{"add", "group", "notify"},
		want:                notifyChannelMessage,
		channelType:         model.ChannelTypeGroup,
		rejectsWithoutWrite: true,
	},
	{
		testName:                  "Notify subscribe on a public project does not open the editor without Reporter",
		parameters:                []string{"add", "group/project", "notify"},
		mockGitlab:                true,
		want:                      "Successfully subscribed to group/project.\n" + templateEditPermissionMessage,
		mattermostURL:             "example.com",
		publicProjectNoMembership: true,
	},
	{
		testName:      "Notify subscribe on a group does not open the editor without Reporter",
		parameters:    []string{"add", "group", "notify"},
		mockGitlab:    true,
		groupOnly:     true,
		want:          "Successfully subscribed to group.\n" + templateEditPermissionMessage,
		mattermostURL: "example.com",
	},
	{
		testName:                  "Non-member can subscribe to a public project",
		parameters:                []string{"add", "group/project", "issues"},
		mockGitlab:                true,
		want:                      subscribeSuccessMessage,
		webhookInfo:               []*gitlab.WebhookInfo{{}},
		mattermostURL:             "example.com",
		publicProjectNoMembership: true,
		expectHookLookup:          true,
	},
	{
		testName:                  "Non-member cannot subscribe to confidential issues on a public project",
		parameters:                []string{"add", "group/project", "confidential_issues"},
		mockGitlab:                true,
		want:                      "You don't have the permissions to subscribe to confidential issues for this project.",
		mattermostURL:             "example.com",
		publicProjectNoMembership: true,
		noAccess:                  true,
	},
	{
		testName:            "Subscription fails when label does not exist in project",
		parameters:          []string{"add", "group/project", `issues,merges,label:"invalid"`},
		mockGitlab:          true,
		labels:              []*gitLabAPI.Label{{Name: "bug"}},
		mattermostURL:       "example.com",
		want:                `the label "invalid" does not exist in group/project`,
		rejectsWithoutWrite: true,
	},
	{
		testName:            "Subscription fails when project has no labels",
		parameters:          []string{"add", "group/project", `issues,merges,label:"invalid"`},
		mockGitlab:          true,
		mattermostURL:       "example.com",
		want:                `the label "invalid" does not exist in group/project`,
		rejectsWithoutWrite: true,
	},
	{
		testName:         "Subscription succeeds when label exists in project",
		parameters:       []string{"add", "group/project", `issues,merges,label:"bug"`},
		mockGitlab:       true,
		labels:           []*gitLabAPI.Label{{Name: "bug"}},
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		mattermostURL:    "example.com",
		want:             subscribeSuccessMessage,
		expectHookLookup: true,
	},
	{
		testName:            "Subscription fails when one of multiple labels does not exist in project",
		parameters:          []string{"add", "group/project", `issues,merges,label:"bug",label:"nonexistent"`},
		mockGitlab:          true,
		labels:              []*gitLabAPI.Label{{Name: "bug"}},
		mattermostURL:       "example.com",
		want:                `the label "nonexistent" does not exist in group/project`,
		rejectsWithoutWrite: true,
	},
	{
		testName:         "Subscription succeeds with multiple valid labels in project",
		parameters:       []string{"add", "group/project", `issues,merges,label:"bug",label:"enhancement"`},
		mockGitlab:       true,
		labels:           []*gitLabAPI.Label{{Name: "bug"}, {Name: "enhancement"}},
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		mattermostURL:    "example.com",
		want:             subscribeSuccessMessage,
		expectHookLookup: true,
	},
	{
		testName:            "Subscription fails when project labels API returns error",
		parameters:          []string{"add", "group/project", `issues,merges,label:"bug"`},
		mockGitlab:          true,
		getLabelsErr:        errors.New("500 Internal Server Error"),
		mattermostURL:       "example.com",
		want:                `failed to verify labels for group/project, please try again: 500 Internal Server Error`,
		rejectsWithoutWrite: true,
	},
	{
		testName:            "Subscription fails when label does not exist in group",
		parameters:          []string{"add", "group", `issues,label:"invalid"`},
		mockGitlab:          true,
		groupOnly:           true,
		groupLabels:         []*gitLabAPI.GroupLabel{{Name: "bug"}},
		mattermostURL:       "example.com",
		want:                `the label "invalid" does not exist in group`,
		rejectsWithoutWrite: true,
	},
	{
		testName:            "Subscription fails when group labels API returns error",
		parameters:          []string{"add", "group", `issues,label:"bug"`},
		mockGitlab:          true,
		groupOnly:           true,
		getLabelsErr:        errors.New("500 Internal Server Error"),
		mattermostURL:       "example.com",
		want:                `failed to verify labels for group, please try again: 500 Internal Server Error`,
		rejectsWithoutWrite: true,
	},
	{
		testName:            "Subscription fails when 404 Not Found returned when checking group labels",
		parameters:          []string{"add", "group", `issues,label:"bug"`},
		mockGitlab:          true,
		groupOnly:           true,
		getLabelsErr:        errors.New("404 Not Found"),
		mattermostURL:       "example.com",
		want:                `failed to verify labels for group, please try again: 404 Not Found`,
		rejectsWithoutWrite: true,
	},
	{
		testName:         "Subscription succeeds when label exists in group",
		parameters:       []string{"add", "group", `issues,label:"bug"`},
		mockGitlab:       true,
		groupOnly:        true,
		groupLabels:      []*gitLabAPI.GroupLabel{{Name: "bug"}},
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		mattermostURL:    "example.com",
		want:             "Successfully subscribed to group.\nA Webhook is needed, run ```/gitlab webhook add group``` to create one now.",
		expectHookLookup: true,
	},
	{
		testName:         "Subscription succeeds when label exists in subgroup",
		parameters:       []string{"add", "group", `issues,label:"subgroup-label"`},
		mockGitlab:       true,
		groupOnly:        true,
		groupLabels:      []*gitLabAPI.GroupLabel{{Name: "subgroup-label"}},
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		mattermostURL:    "example.com",
		want:             "Successfully subscribed to group.\nA Webhook is needed, run ```/gitlab webhook add group``` to create one now.",
		expectHookLookup: true,
	},
	{
		testName:         "Subscription succeeds for user namespace with label filter",
		parameters:       []string{"add", "user", `issues,label:"bug"`},
		mockGitlab:       true,
		userOnly:         true,
		webhookInfo:      []*gitlab.WebhookInfo{{}},
		mattermostURL:    "example.com",
		want:             "Successfully subscribed to user.\nA Webhook is needed, run ```/gitlab webhook add user``` to create one now.",
		expectHookLookup: true,
	},
	{
		testName:                "Subscription rejected without write when instance changes before write",
		parameters:              []string{"add", "user", `issues,label:"bug"`},
		mockGitlab:              true,
		userOnly:                true,
		switchInstanceOnResolve: true,
		mattermostURL:           "example.com",
		want:                    "GitLab instance configuration changed while processing the subscription. Please try again.",
		rejectsWithoutWrite:     true,
	},
	{
		testName:              "Subscription synchronizes write with effectiveLock and blocks concurrent instance switch",
		parameters:            []string{"add", "user", `issues,label:"bug"`},
		mockGitlab:            true,
		userOnly:              true,
		webhookInfo:           []*gitlab.WebhookInfo{{}},
		mattermostURL:         "example.com",
		assertLockHeldOnKVSet: true,
		want:                  "Successfully subscribed to user.\nA Webhook is needed, run ```/gitlab webhook add user``` to create one now.",
		expectHookLookup:      true,
	},
}

func TestStarOmitsNotifyWhenTheSettingIsOff(t *testing.T) {
	features := omitNotifyFeature(subscription.NormalizeFeatures("*"))
	assert.NotContains(t, features, "notify")
	assert.Contains(t, features, "issues")
	assert.Empty(t, (&Plugin{}).notifySubscriptionRefusal("channel", features, "*", &configuration{}))
}

func TestSubscribeCommand(t *testing.T) {
	for _, test := range subscribeCommandTests {
		t.Run(test.testName, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)

			channelID := "12345"
			userInfo := &gitlab.UserInfo{
				UserID: "user_id",
			}

			p, api := getTestPlugin(t, mockCtrl, test)
			config := &configuration{}
			if strings.Contains(strings.Join(test.parameters, " "), "notify") && !test.notifySettingOff {
				config.EnableNotify = true
			}
			subscribeMessage, _ := p.subscribeCommand(context.Background(), test.parameters, channelID, config, userInfo)

			assert.Equal(t, test.want, subscribeMessage, "Subscribe command message should be the same.")
			if strings.Contains(test.want, templateEditPermissionMessage) {
				api.AssertNotCalled(t, "PublishWebSocketEvent", wsEventMessageTemplate, mock.Anything, mock.Anything)
			}
			if test.rejectsWithoutWrite {
				api.AssertNotCalled(t, "KVSet", SubscriptionsKey, mock.Anything)
				api.AssertNotCalled(t, "KVSetWithOptions", SubscriptionsKey, mock.Anything, mock.Anything)
			}
			if test.assertLockHeldOnKVSet {
				api.AssertCalled(t, "KVSetWithOptions", SubscriptionsKey, mock.Anything, mock.Anything)
			}
		})
	}
}

type webhookCommandTest struct {
	testName    string
	parameters  []string
	scope       string
	webhookInfo []*gitlab.WebhookInfo
	want        string
	siteURL     string
	webhook     *gitlab.WebhookInfo
	wantToken   string
	wantURL     string
}

const (
	testConfiguredHookValue = "configured-hook-value"
	testDefaultWebhookURL   = "https://example.com/" + inboundWebhookURL
)

var listWebhookCommandTests = []webhookCommandTest{
	{
		testName:   "List Project hooks",
		parameters: []string{"list", "group/project"},
		scope:      "project",
		webhookInfo: []*gitlab.WebhookInfo{
			{
				URL:                      "http://yourURL/plugins/com.github.manland.mattermost-plugin-gitlab/webhook",
				PushEvents:               true,
				IssuesEvents:             true,
				ConfidentialIssuesEvents: true,
				MergeRequestsEvents:      true,
				TagPushEvents:            true,
				NoteEvents:               true,
				JobEvents:                false,
				PipelineEvents:           false,
				WikiPageEvents:           false,
			},
		},
		want: "\n\n`http://yourURL/plugins/com.github.manland.mattermost-plugin-gitlab/webhook`" + `
Triggers:
* Push Events
* Tag Push Events
* Comments
* Issues Events
* Confidential Issues Events
* Merge Request Events
`,
	},
	{
		testName:   "List multiple project hooks",
		parameters: []string{"list", "group/project"},
		scope:      "project",
		webhookInfo: []*gitlab.WebhookInfo{
			{
				URL:        "http://yourURL/plugins/com.github.manland.mattermost-plugin-gitlab/webhook",
				PushEvents: true,
			},
			{
				URL:        "http://anotherURL",
				PushEvents: true,
			},
		},
		want: "\n\n`http://yourURL/plugins/com.github.manland.mattermost-plugin-gitlab/webhook`" + `
Triggers:
* Push Events
` + "\n\n`http://anotherURL`" + `
Triggers:
* Push Events
`,
	},
	{
		testName:   "List Group hooks",
		parameters: []string{"list", "group"},
		scope:      "group",
		webhookInfo: []*gitlab.WebhookInfo{
			{
				URL:                      "http://yourURL/plugins/com.github.manland.mattermost-plugin-gitlab/webhook",
				PushEvents:               true,
				IssuesEvents:             true,
				ConfidentialIssuesEvents: true,
				MergeRequestsEvents:      true,
				TagPushEvents:            true,
				NoteEvents:               true,
				JobEvents:                false,
				PipelineEvents:           false,
				WikiPageEvents:           false,
			},
		},
		want: "\n\n`http://yourURL/plugins/com.github.manland.mattermost-plugin-gitlab/webhook`" + `
Triggers:
* Push Events
* Tag Push Events
* Comments
* Issues Events
* Confidential Issues Events
* Merge Request Events
`,
	},
	{
		testName:   "Unrecognized sub command",
		parameters: []string{"invalid", "group"},
		want:       "Unknown webhook command: invalid",
	},
	{
		testName:   "Webhook help",
		parameters: []string{"help"},
		want:       webhookHelpText(),
	},
	{
		testName:   "List missing namespace",
		parameters: []string{"list"},
		want:       "Unknown action, please use `/gitlab help` to see all actions available.",
	},
}

func TestListWebhookCommand(t *testing.T) {
	for _, test := range listWebhookCommandTests {
		t.Run(test.testName, func(t *testing.T) {
			p := new(Plugin)

			mockCtrl := gomock.NewController(t)
			mockedClient := mocks.NewMockGitlab(mockCtrl)

			encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

			p.configuration = &configuration{
				EncryptionKey: testEncryptionKey,
			}

			api := &plugintest.API{}
			api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
			p.SetAPI(api)
			p.client = pluginapi.NewClient(api, p.Driver)

			switch test.scope {
			case "project":
				mockedClient.EXPECT().GetProjectHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(test.webhookInfo, nil)
				mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "project", false, nil)
				p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)
			case "group":
				mockedClient.EXPECT().GetGroupHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(test.webhookInfo, nil)
				mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "", false, nil)
				p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)
			}

			got := p.webhookCommand(context.Background(), test.parameters, &gitlab.UserInfo{}, true)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestListWebhookCommandNamespaceNotAllowed(t *testing.T) {
	p := new(Plugin)

	mockCtrl := gomock.NewController(t)
	mockedClient := mocks.NewMockGitlab(mockCtrl)
	mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("other-group", "project", false, nil)
	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

	encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

	p.configuration = &configuration{
		EncryptionKey: testEncryptionKey,
		GitlabGroup:   "allowed-group",
	}

	api := &plugintest.API{}
	api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	got := p.webhookCommand(context.Background(), []string{"list", "other-group/project"}, &gitlab.UserInfo{}, true)

	assert.Contains(t, got, "only repositories in the allowed-group namespace are allowed")
}

func getTestPlugin(t *testing.T, mockCtrl *gomock.Controller, test subscribeCommandTest) (*Plugin, *plugintest.API) {
	p := new(Plugin)

	accessLevel := gitLabAPI.OwnerPermissions
	if test.noAccess {
		accessLevel = gitLabAPI.GuestPermissions
	}

	mockedClient := mocks.NewMockGitlab(mockCtrl)
	switch {
	case !test.mockGitlab:
	case test.userOnly:
		if test.switchInstanceOnResolve {
			newClient := mocks.NewMockGitlab(mockCtrl)
			mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, *gitlab.UserInfo, *oauth2.Token, string, bool) (string, string, bool, error) {
					p.gitlabClient = newClient
					return "user", "", true, nil
				})
		} else {
			mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("user", "", true, nil)
		}
		if test.expectHookLookup {
			mockedClient.EXPECT().GetGroupHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(test.webhookInfo, test.projectHookErr)
		}
	case test.groupOnly:
		mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("group", "", false, nil)
		if test.getGroupErr != nil {
			mockedClient.EXPECT().GetGroup(gomock.Any(), gomock.Any(), gomock.Any(), "group", "").Return(nil, test.getGroupErr)
			break
		}
		if strings.Contains(strings.Join(test.parameters, " "), "confidential_issues") {
			mockedClient.EXPECT().GetGroup(gomock.Any(), gomock.Any(), gomock.Any(), "group", "").Return(&gitLabAPI.Group{}, nil)
		}
		if strings.Contains(strings.Join(test.parameters, " "), "label:") {
			mockedClient.EXPECT().GetGroupLabels(gomock.Any(), gomock.Any(), "group", gomock.Any()).Return(test.groupLabels, test.getLabelsErr)
		}
		if test.expectHookLookup {
			mockedClient.EXPECT().GetGroupHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(test.webhookInfo, test.projectHookErr)
		}
		if strings.Contains(strings.Join(test.parameters, " "), "notify") {
			mockedClient.EXPECT().GroupAccessLevel(gomock.Any(), gomock.Any(), gomock.Any(), "group").Return(gitLabAPI.GuestPermissions, nil)
		}
	default:
		mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("group", "project", false, nil)
		switch {
		case test.getProjectErr != nil:
			mockedClient.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, test.getProjectErr)
		case test.publicProjectNoMembership:
			projectCall := mockedClient.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(&gitLabAPI.Project{
				Visibility: gitLabAPI.PublicVisibility,
			}, nil)
			// Subscribe checks visibility, then a notify subscription checks the role again.
			if strings.Contains(strings.Join(test.parameters, " "), "notify") {
				projectCall.Times(2)
			}
		default:
			mockedClient.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(&gitLabAPI.Project{
				Permissions: &gitLabAPI.Permissions{
					ProjectAccess: &gitLabAPI.ProjectAccess{
						AccessLevel: accessLevel,
					},
				},
			}, nil)
		}

		if strings.Contains(strings.Join(test.parameters, " "), "label:") {
			mockedClient.EXPECT().GetLabels(gomock.Any(), gomock.Any(), "group/project", gomock.Any()).Return(test.labels, test.getLabelsErr)
		}

		if test.expectHookLookup {
			mockedClient.EXPECT().GetProjectHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(test.webhookInfo, test.projectHookErr)
			if test.projectHookErr == nil {
				mockedClient.EXPECT().GetGroupHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(test.webhookInfo, test.projectHookErr)
			}
		}
	}

	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

	conf := &model.Config{}
	conf.ServiceSettings.SiteURL = &test.mattermostURL

	encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

	p.configuration = &configuration{
		EncryptionKey: testEncryptionKey,
	}

	info := gitlab.UserInfo{
		UserID:         "user_id",
		GitlabUsername: "gitlab_username",
	}

	jsonInfo, err := json.Marshal(info)
	require.NoError(t, err)

	var subVal []byte

	api := &plugintest.API{}
	api.On("GetConfig", mock.Anything).Return(conf)
	api.On("KVGet", "user_id_usertoken").Return([]byte(encryptedToken), nil)
	if strings.Contains(strings.Join(test.parameters, " "), "notify") {
		// Notify checks the GitLab role after the subscribe check, so the user record is read twice.
		api.On("KVGet", "user_id_userinfo").Return(jsonInfo, nil)
	} else {
		api.On("KVGet", "user_id_userinfo").Return(subVal, nil).Once()
		api.On("KVGet", "user_id_gitlabtoken").Return(jsonInfo, nil).Once()
	}
	api.On("KVGet", "subscriptions").Return(subVal, nil)

	api.On("KVSet", mock.Anything, mock.Anything).Return(nil)
	if test.assertLockHeldOnKVSet {
		api.On("KVSetWithOptions", SubscriptionsKey, mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).
			Run(func(args mock.Arguments) {
				if p.effectiveLock.TryLock() {
					p.effectiveLock.Unlock()
					t.Errorf("effectiveLock was not held during subscription KVSetWithOptions")
				}
			}).Return(true, nil).Once()
	}
	api.On("KVSetWithOptions", mock.AnythingOfType("string"), mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil)
	api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	api.On("LogWarn",
		mock.AnythingOfType("string"),
		mock.AnythingOfType("string"),
		mock.AnythingOfType("string"),
		mock.AnythingOfType("string"),
		mock.AnythingOfType("string"))
	api.On("LogDebug",
		mock.AnythingOfType("string"),
		mock.AnythingOfType("string"),
		mock.AnythingOfType("string"))
	channelType := test.channelType
	if channelType == "" {
		channelType = model.ChannelTypeOpen
	}
	api.On("GetChannel", mock.Anything).Return(&model.Channel{Id: "12345", TeamId: "team-id", Type: channelType}, nil)
	api.On("GetTeamMember", "team-id", "bot-id").Return(&model.TeamMember{TeamId: "team-id", UserId: "bot-id"}, nil)
	api.On("GetChannelMember", mock.Anything, "bot-id").Return(&model.ChannelMember{ChannelId: "12345", UserId: "bot-id"}, nil)
	api.On("HasPermissionToChannel", "bot-id", mock.Anything, model.PermissionCreatePost).Return(true, nil)

	p.BotUserID = "bot-id"
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	return p, api
}

var exampleWebhookWithAlltriggers = &gitlab.WebhookInfo{
	URL:                      "https://example.com",
	PushEvents:               true,
	TagPushEvents:            true,
	NoteEvents:               true,
	ConfidentialNoteEvents:   true,
	IssuesEvents:             true,
	ConfidentialIssuesEvents: true,
	MergeRequestsEvents:      true,
	JobEvents:                true,
	PipelineEvents:           true,
	WikiPageEvents:           true,
	EnableSSLVerification:    true,
}

const allTriggersFormated = `
SSL Verification Enabled
Triggers:
* Push Events
* Tag Push Events
* Comments
* Confidential Comments
* Issues Events
* Confidential Issues Events
* Merge Request Events
* Job Events
* Pipeline Events
* Wiki Page Events
`

var addWebhookCommandTests = []webhookCommandTest{
	{
		testName:   "Create project hook with defaults",
		parameters: []string{"add", "group/project"},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  testConfiguredHookValue,
	},
	{
		testName:   "Create project hook with all trigers",
		parameters: []string{"add", "group/project", "*"},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  testConfiguredHookValue,
	},
	{
		testName:   "Create project hook with explicit default URL",
		parameters: []string{"add", "group/project", "*", testDefaultWebhookURL},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  testConfiguredHookValue,
	},
	{
		testName:   "Create project hook with explicit default URL and trailing slash",
		parameters: []string{"add", "group/project", "*", testDefaultWebhookURL + "/"},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com/",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  testConfiguredHookValue,
		wantURL:    testDefaultWebhookURL,
	},
	{
		testName:   "Create project hook with explicit trigers",
		parameters: []string{"add", "group/project", "PushEvents,MergeRequestEvents"},
		want: "Webhook Created:\n\n\n`https://example.com`" + `
Triggers:
* Push Events
* Merge Request Events
`,
		siteURL: "https://example.com",
		webhook: &gitlab.WebhookInfo{
			URL:                 "https://example.com",
			PushEvents:          true,
			MergeRequestsEvents: true,
		},
		wantToken: testConfiguredHookValue,
	},
	{
		testName:   "Create project hook with explicit URL and token",
		parameters: []string{"add", "group/project", "*", "https://anothersite.com", "custom-token"},
		want:       "Webhook Created:\n\n\n`https://anothersite.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		wantToken:  "custom-token",
		webhook: &gitlab.WebhookInfo{
			URL:                      "https://anothersite.com",
			EnableSSLVerification:    true,
			PushEvents:               true,
			TagPushEvents:            true,
			NoteEvents:               true,
			ConfidentialNoteEvents:   true,
			IssuesEvents:             true,
			ConfidentialIssuesEvents: true,
			MergeRequestsEvents:      true,
			JobEvents:                true,
			PipelineEvents:           true,
			WikiPageEvents:           true,
		},
	},
	{
		testName:   "Create project hook with explicit token",
		parameters: []string{"add", "group/project", "*", "https://example.com", "1234abcd"},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  "1234abcd",
	},
	{
		testName:   "Create Group hook with defaults",
		parameters: []string{"add", "group"},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		scope:      "group",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  testConfiguredHookValue,
	},
	{
		testName:   "Create Group hook with explicit URL and token",
		parameters: []string{"add", "group", "*", "https://anothersite.com", "custom-token"},
		want:       "Webhook Created:\n\n\n`https://example.com`" + allTriggersFormated,
		siteURL:    "https://example.com",
		scope:      "group",
		webhook:    exampleWebhookWithAlltriggers,
		wantToken:  "custom-token",
	},
}

func TestAddWebhookCommand(t *testing.T) {
	for _, test := range addWebhookCommandTests {
		t.Run(test.testName, func(t *testing.T) {
			p := new(Plugin)

			mockCtrl := gomock.NewController(t)
			mockedClient := mocks.NewMockGitlab(mockCtrl)

			var gotOptions *gitlab.AddWebhookOptions
			if test.scope == "group" {
				mockedClient.EXPECT().NewGroupHook(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *gitlab.UserInfo, _ *oauth2.Token, _ string, opts *gitlab.AddWebhookOptions) (*gitlab.WebhookInfo, error) {
						gotOptions = opts
						return test.webhook, nil
					})
				mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "", false, nil)
			} else {
				project := &gitLabAPI.Project{ID: 4}
				mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "project", false, nil)
				mockedClient.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(project, nil)
				mockedClient.EXPECT().NewProjectHook(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *gitlab.UserInfo, _ *oauth2.Token, _ any, opts *gitlab.AddWebhookOptions) (*gitlab.WebhookInfo, error) {
						gotOptions = opts
						return test.webhook, nil
					})
			}
			p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

			p.client = newAddWebhookTestClient(p, test.siteURL)

			got := p.webhookCommand(context.Background(), test.parameters, &gitlab.UserInfo{}, true)

			assert.Equal(t, test.want, got)
			require.NotNil(t, gotOptions)
			assert.Equal(t, test.wantToken, gotOptions.Token)
			if test.wantURL != "" {
				assert.Equal(t, test.wantURL, gotOptions.URL)
			}
		})
	}
}

func TestWebhookEventListClosesAfterAllEvents(t *testing.T) {
	events := webhookEventAutocompleteItems("/gitlab webhook add group/proj ")
	require.NotEmpty(t, events)
	for _, item := range events {
		assert.NotEmpty(t, item.HelpText, item.Item)
	}
	assert.Empty(t, webhookEventAutocompleteItems("/gitlab webhook add group/proj * "))
	assert.Empty(t, webhookEventAutocompleteItems("/gitlab webhook add group/proj *noSSL "))
	assert.NotEmpty(t, webhookEventAutocompleteItems("/gitlab webhook add group/proj PipelineEvents "))
	assert.NotEmpty(t, webhookEventAutocompleteItems("/gitlab webhook add group/proj *"))
}

func TestWebhookAddNotifyRedirectsToNotifyCommand(t *testing.T) {
	p := new(Plugin)
	got := p.webhookCommand(context.Background(), []string{"add", "group/proj", "notify", "all-branches"}, &gitlab.UserInfo{}, true)
	assert.Contains(t, got, "/gitlab notify add group/proj all-branches")
	assert.NotContains(t, got, "Webhook Created")
}

func TestAddWebhookCommandCustomURLRequiresToken(t *testing.T) {
	tests := []struct {
		name       string
		parameters []string
	}{
		{name: "project hook", parameters: []string{"add", "group/project", "*", "https://anothersite.com"}},
		{name: "group hook", parameters: []string{"add", "group", "*", "https://anothersite.com"}},
		{name: "default URL with extra path", parameters: []string{"add", "group/project", "*", testDefaultWebhookURL + "/extra"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			p := new(Plugin)

			mockCtrl := gomock.NewController(t)
			p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mocks.NewMockGitlab(mockCtrl), false)
			p.client = newAddWebhookTestClient(p, "https://example.com")

			got := p.webhookCommand(context.Background(), test.parameters, &gitlab.UserInfo{}, true)

			assert.Equal(t, customWebhookURLTokenRequiredMessage, got)
		})
	}
}

func newAddWebhookTestClient(p *Plugin, siteURL string) *pluginapi.Client {
	conf := &model.Config{}
	conf.ServiceSettings.SiteURL = new(siteURL)

	encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

	p.configuration = &configuration{
		EncryptionKey: testEncryptionKey,
		WebhookSecret: testConfiguredHookValue,
	}

	api := &plugintest.API{}
	api.On("GetConfig", mock.Anything).Return(conf)
	api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
	api.On("LogAuditRec", mock.Anything).Maybe()
	p.SetAPI(api)
	return pluginapi.NewClient(api, p.Driver)
}

func TestAddWebhookCommandNamespaceNotAllowed(t *testing.T) {
	p := new(Plugin)

	mockCtrl := gomock.NewController(t)
	mockedClient := mocks.NewMockGitlab(mockCtrl)
	mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("other-group", "project", false, nil)
	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

	conf := &model.Config{}
	conf.ServiceSettings.SiteURL = new("https://example.com")

	encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

	p.configuration = &configuration{
		EncryptionKey: testEncryptionKey,
		GitlabGroup:   "allowed-group",
	}

	api := &plugintest.API{}
	api.On("GetConfig", mock.Anything).Return(conf)
	api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
	api.On("LogAuditRec", mock.Anything).Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	got := p.webhookCommand(context.Background(), []string{"add", "other-group/project"}, &gitlab.UserInfo{}, true)

	assert.Contains(t, got, "only repositories in the allowed-group namespace are allowed")
}

func TestAddWebhookCommandForbidden(t *testing.T) {
	p := new(Plugin)

	mockCtrl := gomock.NewController(t)
	mockedClient := mocks.NewMockGitlab(mockCtrl)
	mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "project", false, nil)
	mockedClient.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(&gitLabAPI.Project{ID: 4}, nil)
	mockedClient.EXPECT().NewProjectHook(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, gitlab.ErrForbidden)
	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

	conf := &model.Config{}
	conf.ServiceSettings.SiteURL = new("https://example.com")

	encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

	p.configuration = &configuration{EncryptionKey: testEncryptionKey}

	api := &plugintest.API{}
	api.On("GetConfig", mock.Anything).Return(conf)
	api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
	api.On("LogAuditRec", mock.Anything).Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	got := p.webhookCommand(context.Background(), []string{"add", "group/project"}, &gitlab.UserInfo{}, true)

	assert.Contains(t, got, "You don't have permission to manage webhooks for the repository `group/project`")
	assert.Contains(t, got, "Maintainer or Owner access")
}

func TestListWebhookCommandForbidden(t *testing.T) {
	p := new(Plugin)

	mockCtrl := gomock.NewController(t)
	mockedClient := mocks.NewMockGitlab(mockCtrl)
	mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "", false, nil)
	mockedClient.EXPECT().GetGroupHooks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, gitlab.ErrForbidden)
	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

	encryptedToken, _ := encrypt([]byte(testEncryptionKey), testGitlabToken)

	p.configuration = &configuration{EncryptionKey: testEncryptionKey}

	api := &plugintest.API{}
	api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	got := p.webhookCommand(context.Background(), []string{"list", "group"}, &gitlab.UserInfo{}, true)

	assert.Contains(t, got, "You don't have permission to manage webhooks for the group `group`")
	assert.Contains(t, got, "Maintainer or Owner access")
}

type instanceNameTestCase struct {
	name         string
	parameters   []string
	instanceName string
	exists       bool
}

var instanceNameTestCases = []instanceNameTestCase{
	{"single word", []string{"SimpleInstance"}, "SimpleInstance", true},
	{"whitespace in name", []string{"Gitlab", "Test", "Instance"}, "Gitlab Test Instance", true},
	{"multiple whitespaces", []string{"My", "Corporate", "GitLab", "Server"}, "My Corporate GitLab Server", true},
	{"leading and trailing whitespaces", []string{" Test", "Instance", "Name "}, "Test Instance Name", true},
	{"non-existent instance", []string{"NonExistent", "Instance"}, "NonExistent Instance", false},
}

func setupInstanceCommandTest(t *testing.T, instanceList []string, instanceConfig map[string]InstanceConfiguration) (*Plugin, *string, *plugintest.API) {
	t.Helper()
	p := new(Plugin)
	p.configuration = &configuration{EncryptionKey: testEncryptionKey}

	instanceListJSON, _ := json.Marshal(instanceList)
	instanceConfigJSON, _ := json.Marshal(instanceConfig)

	var capturedMessage string
	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
	api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)
	api.On("KVGet", tokenHostBindingMigratedKey).Return([]byte(tokenHostBindingLocked), nil).Maybe()
	api.On("KVSetWithOptions", mock.AnythingOfType("string"), mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil)
	api.On("SavePluginConfig", mock.Anything).Return(nil)
	api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	// Installing or uninstalling an instance re-registers the slash command so autocomplete
	// reflects whether a GitLab instance is still configured, and notifies the other nodes.
	api.On("GetBundlePath").Return("..", nil).Maybe()
	api.On("RegisterCommand", mock.AnythingOfType("*model.Command")).Return(nil).Maybe()
	api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil).Maybe()

	siteURL := "https://mattermost.example.com"
	conf := &model.Config{}
	conf.ServiceSettings.SiteURL = &siteURL
	api.On("GetConfig", mock.Anything).Return(conf)

	api.On("SendEphemeralPost", mock.Anything, mock.MatchedBy(func(post *model.Post) bool {
		capturedMessage = post.Message
		return true
	})).Return(&model.Post{})

	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	return p, &capturedMessage, api
}

func TestAdminProtectedCommands(t *testing.T) {
	t.Run("instance commands require admin", func(t *testing.T) {
		testCases := []struct {
			name       string
			parameters []string
		}{
			{"list", []string{"list"}},
			{"install", []string{"install"}},
			{"edit", []string{"edit", "test-instance"}},
			{"uninstall", []string{"uninstall", "test-instance"}},
			{"set-default", []string{"set-default", "test-instance"}},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				p := new(Plugin)
				p.configuration = &configuration{EncryptionKey: testEncryptionKey}

				// Mock a non-admin user
				nonAdminUser := &model.User{
					Id:    "user_id",
					Roles: "system_user",
				}

				api := &plugintest.API{}
				api.On("GetUser", "user_id").Return(nonAdminUser, nil)

				var capturedMessage string
				api.On("SendEphemeralPost", mock.Anything, mock.MatchedBy(func(post *model.Post) bool {
					capturedMessage = post.Message
					return true
				})).Return(&model.Post{})

				p.SetAPI(api)
				p.client = pluginapi.NewClient(api, p.Driver)

				args := &model.CommandArgs{UserId: "user_id", ChannelId: "channel_id"}

				_, _ = p.handleInstance(args, tc.parameters)

				assert.Contains(t, capturedMessage, "Only System Admins are allowed to manage instances.")
			})
		}
	})

	t.Run("instance commands allowed for admin", func(t *testing.T) {
		p := new(Plugin)
		p.configuration = &configuration{EncryptionKey: testEncryptionKey}

		// Mock admin user
		adminUser := &model.User{
			Id:    "admin_id",
			Roles: "system_admin system_user",
		}

		instanceList := []string{"test-instance"}
		instanceConfig := map[string]InstanceConfiguration{"test-instance": {GitlabURL: "https://gitlab.example.com"}}
		instanceListJSON, _ := json.Marshal(instanceList)
		instanceConfigJSON, _ := json.Marshal(instanceConfig)

		api := &plugintest.API{}
		api.On("GetUser", "admin_id").Return(adminUser, nil)
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)

		var capturedMessage string
		api.On("SendEphemeralPost", mock.Anything, mock.MatchedBy(func(post *model.Post) bool {
			capturedMessage = post.Message
			return true
		})).Return(&model.Post{})

		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		args := &model.CommandArgs{UserId: "admin_id", ChannelId: "channel_id"}

		_, _ = p.handleInstance(args, []string{"list"})

		// Should show instance list, not an error
		assert.Contains(t, capturedMessage, "test-instance")
		assert.NotContains(t, capturedMessage, "Only System Admins")
	})
}

func TestInstanceCommands(t *testing.T) {
	args := &model.CommandArgs{UserId: "user_id", ChannelId: "channel_id"}

	t.Run("set-default", func(t *testing.T) {
		for _, tc := range instanceNameTestCases {
			t.Run("set-default "+tc.name, func(t *testing.T) {
				instanceList := []string{tc.instanceName}
				if !tc.exists {
					instanceList = []string{"Other Instance"}
				}
				p, msg, _ := setupInstanceCommandTest(t, instanceList, nil)
				_, _ = p.handleSetDefaultInstance(args, tc.parameters)
				if tc.exists {
					assert.Contains(t, *msg, "Instance '"+tc.instanceName+"' has been set as the default.")
				} else {
					assert.Contains(t, *msg, "does not exist")
				}
			})
		}
		t.Run("no parameters", func(t *testing.T) {
			p, msg, _ := setupInstanceCommandTest(t, nil, nil)
			_, _ = p.handleSetDefaultInstance(args, []string{})
			assert.Contains(t, *msg, "Please specify the instance name.")
		})
	})

	t.Run("uninstall", func(t *testing.T) {
		for _, tc := range instanceNameTestCases {
			t.Run("uninstall "+tc.name, func(t *testing.T) {
				instanceList := []string{tc.instanceName}
				config := map[string]InstanceConfiguration{tc.instanceName: {GitlabURL: "https://gitlab.example.com"}}
				if !tc.exists {
					instanceList = []string{"Other Instance"}
					config = map[string]InstanceConfiguration{"Other Instance": {GitlabURL: "https://gitlab.example.com"}}
				}
				p, msg, _ := setupInstanceCommandTest(t, instanceList, config)
				_, _ = p.handleUnInstallInstance(args, tc.parameters)
				if tc.exists {
					assert.Contains(t, *msg, "Instance '"+tc.instanceName+"' has been uninstalled.")
				} else {
					assert.Contains(t, *msg, "not found in the list")
				}
			})
		}
		t.Run("no parameters", func(t *testing.T) {
			p, msg, _ := setupInstanceCommandTest(t, nil, nil)
			_, _ = p.handleUnInstallInstance(args, []string{})
			assert.Contains(t, *msg, "Please specify the instance name.")
		})
		t.Run("clears DefaultInstanceName when last default instance is uninstalled", func(t *testing.T) {
			instanceList := []string{"production"}
			config := map[string]InstanceConfiguration{"production": {GitlabURL: "https://gitlab.example.com"}}
			p, msg, api := setupInstanceCommandTest(t, instanceList, config)
			p.configuration.DefaultInstanceName = "production"

			var savedConfig map[string]any
			api.ExpectedCalls = slices.DeleteFunc(api.ExpectedCalls, func(c *mock.Call) bool { return c.Method == "SavePluginConfig" })
			api.On("SavePluginConfig", mock.MatchedBy(func(m map[string]any) bool {
				savedConfig = m
				return true
			})).Return(nil).Once()

			_, _ = p.handleUnInstallInstance(args, []string{"production"})
			assert.Equal(t, "Instance 'production' has been uninstalled. No instances remain.", *msg)
			require.NotNil(t, savedConfig)
			assert.Equal(t, "", savedConfig["defaultinstancename"])
		})
		t.Run("reassigns DefaultInstanceName to next available instance when default is uninstalled", func(t *testing.T) {
			instanceList := []string{"production", "staging"}
			config := map[string]InstanceConfiguration{
				"production": {GitlabURL: "https://gitlab.example.com"},
				"staging":    {GitlabURL: "https://staging.gitlab.example.com"},
			}
			p, msg, api := setupInstanceCommandTest(t, instanceList, config)
			p.configuration.DefaultInstanceName = "production"

			var savedConfig map[string]any
			api.ExpectedCalls = slices.DeleteFunc(api.ExpectedCalls, func(c *mock.Call) bool { return c.Method == "SavePluginConfig" })
			api.On("SavePluginConfig", mock.MatchedBy(func(m map[string]any) bool {
				savedConfig = m
				return true
			})).Return(nil).Once()

			_, _ = p.handleUnInstallInstance(args, []string{"production"})
			assert.Equal(t, "Instance 'production' has been uninstalled. 'staging' is now the default instance.", *msg)
			require.NotNil(t, savedConfig)
			assert.Equal(t, "staging", savedConfig["defaultinstancename"])
		})
		t.Run("leaves DefaultInstanceName unchanged when non-default instance is uninstalled", func(t *testing.T) {
			instanceList := []string{"production", "staging"}
			config := map[string]InstanceConfiguration{
				"production": {GitlabURL: "https://gitlab.example.com"},
				"staging":    {GitlabURL: "https://staging.gitlab.example.com"},
			}
			p, msg, api := setupInstanceCommandTest(t, instanceList, config)
			p.configuration.DefaultInstanceName = "production"

			_, _ = p.handleUnInstallInstance(args, []string{"staging"})
			assert.Equal(t, "Instance 'staging' has been uninstalled.", *msg)
			api.AssertNotCalled(t, "SavePluginConfig", mock.Anything)
		})
		t.Run("leaves KV intact when updating DefaultInstanceName fails so retry can succeed", func(t *testing.T) {
			instanceList := []string{"production"}
			config := map[string]InstanceConfiguration{"production": {GitlabURL: "https://gitlab.example.com"}}
			p, msg, api := setupInstanceCommandTest(t, instanceList, config)
			p.configuration.DefaultInstanceName = "production"

			api.ExpectedCalls = slices.DeleteFunc(api.ExpectedCalls, func(c *mock.Call) bool { return c.Method == "SavePluginConfig" })
			api.On("SavePluginConfig", mock.Anything).Return(model.NewAppError("SavePluginConfig", "err", nil, "", 500)).Once()

			_, _ = p.handleUnInstallInstance(args, []string{"production"})
			assert.Contains(t, *msg, "failed to update default instance")
			assert.Equal(t, "production", p.configuration.DefaultInstanceName)
			api.AssertNotCalled(t, "KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything)
		})
		t.Run("recovers on retry when instanceConfigNameListKey save fails after map removal", func(t *testing.T) {
			instanceList := []string{"production", "staging"}
			// Simulate retry where production was already deleted from map, but still in name list.
			configAfterPartialFailure := map[string]InstanceConfiguration{
				"staging": {GitlabURL: "https://staging.gitlab.example.com"},
			}
			p, msg, api := setupInstanceCommandTest(t, instanceList, configAfterPartialFailure)

			var savedList []string
			api.ExpectedCalls = slices.DeleteFunc(api.ExpectedCalls, func(c *mock.Call) bool { return c.Method == "KVSetWithOptions" })
			api.On("KVSetWithOptions", instanceConfigMapKey, mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
			api.On("KVSetWithOptions", instanceConfigNameListKey, mock.MatchedBy(func(raw []byte) bool {
				return json.Unmarshal(raw, &savedList) == nil
			}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()

			_, _ = p.handleUnInstallInstance(args, []string{"production"})
			assert.Contains(t, *msg, "Instance 'production' has been uninstalled.")
			assert.Equal(t, []string{"staging"}, savedList)
		})
	})

	t.Run("edit", func(t *testing.T) {
		t.Run("no parameters", func(t *testing.T) {
			p, msg, _ := setupInstanceCommandTest(t, nil, nil)
			_, _ = p.handleEditInstance(args, []string{})
			assert.Contains(t, *msg, "Please specify the instance name.")
		})
		t.Run("non-existent instance", func(t *testing.T) {
			p, msg, _ := setupInstanceCommandTest(t, []string{"production"}, map[string]InstanceConfiguration{
				"production": {GitlabURL: "https://gitlab.example.com"},
			})
			_, _ = p.handleEditInstance(args, []string{"staging"})
			assert.Contains(t, *msg, "does not exist")
		})
		t.Run("opens interactive dialog pre-populated without leaking secret", func(t *testing.T) {
			clientID := strings.Repeat("a", 64)
			clientSecret := strings.Repeat("b", 64)
			p, _, api := setupInstanceCommandTest(t, []string{"production"}, map[string]InstanceConfiguration{
				"production": {
					GitlabURL:               "https://gitlab.example.com",
					GitlabOAuthClientID:     clientID,
					GitlabOAuthClientSecret: clientSecret,
				},
			})

			var capturedDialog model.OpenDialogRequest
			api.On("OpenInteractiveDialog", mock.MatchedBy(func(req model.OpenDialogRequest) bool {
				capturedDialog = req
				return true
			})).Return(nil).Once()

			_, err := p.handleEditInstance(&model.CommandArgs{UserId: "user_id", ChannelId: "channel_id", TriggerId: "trigger-1"}, []string{"production"})
			require.Nil(t, err)
			assert.Equal(t, "trigger-1", capturedDialog.TriggerId)
			assert.LessOrEqual(t, len(capturedDialog.Dialog.Title), 24)
			assert.Equal(t, "production", capturedDialog.Dialog.State)
			require.Len(t, capturedDialog.Dialog.Elements, 3)
			assert.Equal(t, "https://gitlab.example.com", capturedDialog.Dialog.Elements[0].Default)
			assert.Equal(t, clientID, capturedDialog.Dialog.Elements[1].Default)
			assert.Equal(t, "", capturedDialog.Dialog.Elements[2].Default)
			assert.True(t, capturedDialog.Dialog.Elements[2].Optional)
		})
	})

	t.Run("connect", func(t *testing.T) {
		instanceList := []string{"production"}
		instanceConfig := map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "client-id",
				GitlabOAuthClientSecret: "client-secret",
			},
		}

		t.Run("with default instance configured", func(t *testing.T) {
			p, msg, api := setupInstanceCommandTest(t, instanceList, instanceConfig)
			api.On("KVGet", "user_id"+GitlabUserInfoKey).Return(nil, nil)
			api.On("KVGet", "user_id"+GitlabMigrationTokenKey).Return(nil, nil)
			p.configuration.DefaultInstanceName = "production"
			_, _ = p.handleConnect(args, []string{})
			assert.Contains(t, *msg, "Click here to link your GitLab account")
		})
		t.Run("with legacy plugin settings", func(t *testing.T) {
			p, msg, api := setupInstanceCommandTest(t, nil, nil)
			api.On("KVGet", "user_id"+GitlabUserInfoKey).Return(nil, nil)
			api.On("KVGet", "user_id"+GitlabMigrationTokenKey).Return(nil, nil)
			p.configuration.GitlabURL = "https://gitlab.example.com"
			p.configuration.GitlabOAuthClientID = "client-id"
			p.configuration.GitlabOAuthClientSecret = "client-secret"
			_, _ = p.handleConnect(args, []string{})
			assert.Contains(t, *msg, "Click here to link your GitLab account")
		})
		t.Run("already connected with username", func(t *testing.T) {
			p, msg, api := setupInstanceCommandTest(t, instanceList, instanceConfig)
			userInfo := gitlab.UserInfo{
				UserID:         "user_id",
				GitlabUsername: "testuser",
			}
			userInfoBytes, _ := json.Marshal(userInfo)
			api.On("KVGet", "user_id"+GitlabUserInfoKey).Return(userInfoBytes, nil)
			p.configuration.DefaultInstanceName = "production"
			_, _ = p.handleConnect(args, []string{})
			assert.Contains(t, *msg, "You are already connected to GitLab as `testuser`.")
			assert.Contains(t, *msg, "`/gitlab me`")
			assert.Contains(t, *msg, "`/gitlab disconnect`")
		})
		t.Run("already connected without username", func(t *testing.T) {
			p, msg, api := setupInstanceCommandTest(t, instanceList, instanceConfig)
			userInfo := gitlab.UserInfo{
				UserID: "user_id",
			}
			userInfoBytes, _ := json.Marshal(userInfo)
			api.On("KVGet", "user_id"+GitlabUserInfoKey).Return(userInfoBytes, nil)
			p.configuration.DefaultInstanceName = "production"
			_, _ = p.handleConnect(args, []string{})
			assert.Contains(t, *msg, "You are already connected to GitLab.")
			assert.Contains(t, *msg, "`/gitlab me`")
			assert.Contains(t, *msg, "`/gitlab disconnect`")
		})
		t.Run("unparseable user info fallback to connect link", func(t *testing.T) {
			p, msg, api := setupInstanceCommandTest(t, instanceList, instanceConfig)
			api.On("KVGet", "user_id"+GitlabUserInfoKey).Return([]byte("invalid json"), nil)
			p.configuration.DefaultInstanceName = "production"
			_, _ = p.handleConnect(args, []string{})
			assert.Contains(t, *msg, "Click here to link your GitLab account")
		})
		t.Run("not configured", func(t *testing.T) {
			p, msg, _ := setupInstanceCommandTest(t, nil, nil)
			_, _ = p.handleConnect(args, []string{})
			assert.Contains(t, *msg, "No instance is configured")
		})
	})
}

// TestRefreshEffectiveInstanceReRegistersCommand covers instance install/uninstall, which only
// mutate the KV store and so never reach OnConfigurationChange. Without re-registering, the
// autocomplete keeps offering commands the plugin can no longer serve.
func TestRefreshEffectiveInstanceReRegistersCommand(t *testing.T) {
	setup := func(t *testing.T, instanceList []string, instanceConfig map[string]InstanceConfiguration) (*Plugin, *model.Command) {
		t.Helper()

		instanceListJSON, _ := json.Marshal(instanceList)
		instanceConfigJSON, _ := json.Marshal(instanceConfig)

		var registered *model.Command
		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)
		api.On("GetBundlePath").Return("..", nil)
		api.On("RegisterCommand", mock.MatchedBy(func(command *model.Command) bool {
			registered = command
			return true
		})).Return(nil)

		p := &Plugin{configuration: &configuration{
			DefaultInstanceName: "production",
			EncryptionKey:       testEncryptionKey,
		}}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.refreshLocalEffectiveInstance())

		require.NotNil(t, registered)

		return p, registered
	}

	triggersOf := func(command *model.Command) []string {
		triggers := make([]string, 0, len(command.AutocompleteData.SubCommands))
		for _, sub := range command.AutocompleteData.SubCommands {
			triggers = append(triggers, sub.Trigger)
		}

		return triggers
	}

	t.Run("offers the full command list while an instance is configured", func(t *testing.T) {
		_, registered := setup(t, []string{"production"}, map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "client-id",
				GitlabOAuthClientSecret: "client-secret",
			},
		})

		assert.Contains(t, triggersOf(registered), "todo")
	})

	t.Run("falls back to setup only once the last instance is gone", func(t *testing.T) {
		_, registered := setup(t, nil, nil)

		triggers := triggersOf(registered)
		assert.Contains(t, triggers, "setup")
		assert.NotContains(t, triggers, "todo")
	})
}

// TestExecuteCommandRecognizesKVOnlyInstance guards against the regression fixed by this
// change: a GitLab instance saved only to the KV store (via the setup wizard, see #595) must
// be recognized by ExecuteCommand, not just by handleConnect.
func TestExecuteCommandRecognizesKVOnlyInstance(t *testing.T) {
	instanceList := []string{"production"}
	instanceConfig := map[string]InstanceConfiguration{
		"production": {
			GitlabURL:               "https://gitlab.example.com",
			GitlabOAuthClientID:     "client-id",
			GitlabOAuthClientSecret: "client-secret",
		},
	}
	p, msg, api := setupInstanceCommandTest(t, instanceList, instanceConfig)
	p.configuration.DefaultInstanceName = "production"

	api.On("KVGet", "user_id"+GitlabUserInfoKey).Return(nil, nil)
	api.On("KVGet", "user_id"+GitlabMigrationTokenKey).Return(nil, nil)

	args := &model.CommandArgs{Command: "/gitlab todo", UserId: "user_id", ChannelId: "channel_id"}
	_, _ = p.ExecuteCommand(nil, args)

	assert.NotContains(t, *msg, "Before using this plugin")
	assert.Contains(t, *msg, "You must connect your account to GitLab first")
}

// TestGetAutocompleteDataRecognizesKVOnlyInstance guards against the regression where
// autocomplete stayed limited to setup/about even after completing the setup wizard, because
// it relied on legacy plugin settings rather than the KV-backed instance.
func TestGetAutocompleteDataRecognizesKVOnlyInstance(t *testing.T) {
	instanceList := []string{"production"}
	instanceConfig := map[string]InstanceConfiguration{
		"production": {
			GitlabURL:               "https://gitlab.example.com",
			GitlabOAuthClientID:     "client-id",
			GitlabOAuthClientSecret: "client-secret",
		},
	}
	p, _, _ := setupInstanceCommandTest(t, instanceList, instanceConfig)
	p.configuration.DefaultInstanceName = "production"

	data := p.getAutocompleteData(p.getConfiguration())

	triggers := make([]string, 0, len(data.SubCommands))
	for _, sub := range data.SubCommands {
		triggers = append(triggers, sub.Trigger)
	}
	assert.Contains(t, triggers, "connect")
	assert.Contains(t, triggers, "todo")
}

func setupSettingsCommandTest(t *testing.T) (*Plugin, *string, *plugintest.API) {
	t.Helper()
	p := new(Plugin)
	p.configuration = &configuration{EncryptionKey: testEncryptionKey}

	var capturedMessage string
	api := &plugintest.API{}
	api.On("KVSetWithOptions", mock.AnythingOfType("string"), mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil)
	api.On("KVCompareAndDelete", mock.AnythingOfType("string"), mock.Anything).Return(true, nil).Maybe()

	api.On("SendEphemeralPost", mock.Anything, mock.MatchedBy(func(post *model.Post) bool {
		capturedMessage = post.Message
		return true
	})).Return(&model.Post{})

	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	return p, &capturedMessage, api
}

func TestSettingsCommand(t *testing.T) {
	args := &model.CommandArgs{UserId: "test_user_id", ChannelId: "test_channel_id"}

	t.Run("missing parameters", func(t *testing.T) {
		t.Run("no parameters", func(t *testing.T) {
			p, msg, _ := setupSettingsCommandTest(t)
			info := &gitlab.UserInfo{UserID: "test_user_id", Settings: &gitlab.UserSettings{}}

			res, err := p.handleSettings(context.Background(), args, []string{}, info)
			assert.Nil(t, err)
			assert.NotNil(t, res)
			assert.Equal(t, "Please specify both a setting and value. Use `/gitlab help` for more usage information.", *msg)
		})

		t.Run("setting only", func(t *testing.T) {
			p, msg, _ := setupSettingsCommandTest(t)
			info := &gitlab.UserInfo{UserID: "test_user_id", Settings: &gitlab.UserSettings{}}

			res, err := p.handleSettings(context.Background(), args, []string{"notifications"}, info)
			assert.Nil(t, err)
			assert.NotNil(t, res)
			assert.Equal(t, "Please specify both a setting and value. Use `/gitlab help` for more usage information.", *msg)
		})
	})

	t.Run("invalid value", func(t *testing.T) {
		p, msg, _ := setupSettingsCommandTest(t)
		info := &gitlab.UserInfo{UserID: "test_user_id", Settings: &gitlab.UserSettings{}}

		res, err := p.handleSettings(context.Background(), args, []string{"notifications", "maybe"}, info)
		assert.Nil(t, err)
		assert.NotNil(t, res)
		assert.Equal(t, "Invalid value. Accepted values are: \"on\" or \"off\".", *msg)
	})

	t.Run("unknown setting", func(t *testing.T) {
		p, msg, _ := setupSettingsCommandTest(t)
		info := &gitlab.UserInfo{UserID: "test_user_id", Settings: &gitlab.UserSettings{}}

		res, err := p.handleSettings(context.Background(), args, []string{"unknown", "on"}, info)
		assert.Nil(t, err)
		assert.NotNil(t, res)
		assert.Equal(t, "Unknown setting.", *msg)
	})

	updateTests := []struct {
		name        string
		parameters  []string
		initial     gitlab.UserSettings
		expected    gitlab.UserSettings
		expectedMsg string
		assertMocks func(t *testing.T, api *plugintest.API)
	}{
		{
			name:        "update notifications to on",
			parameters:  []string{"notifications", "on"},
			initial:     gitlab.UserSettings{Notifications: false},
			expected:    gitlab.UserSettings{Notifications: true},
			expectedMsg: "Settings updated: notifications set to on.",
			assertMocks: func(t *testing.T, api *plugintest.API) {
				api.AssertCalled(t, "KVSetWithOptions", "gitlab_user_gitlabusername", []byte("test_user_id"), mock.AnythingOfType("model.PluginKVSetOptions"))
				api.AssertCalled(t, "KVSetWithOptions", "12345_gitlabidusername", []byte("gitlab_user"), mock.AnythingOfType("model.PluginKVSetOptions"))
			},
		},
		{
			name:        "update notifications to off",
			parameters:  []string{"notifications", "off"},
			initial:     gitlab.UserSettings{Notifications: true},
			expected:    gitlab.UserSettings{Notifications: false},
			expectedMsg: "Settings updated: notifications set to off.",
			assertMocks: func(t *testing.T, api *plugintest.API) {
				api.AssertCalled(t, "KVCompareAndDelete", "gitlab_user_gitlabusername", []byte("test_user_id"))
			},
		},
		{
			name:        "update reminders to on",
			parameters:  []string{"reminders", "on"},
			initial:     gitlab.UserSettings{DailyReminder: false},
			expected:    gitlab.UserSettings{DailyReminder: true},
			expectedMsg: "Settings updated: reminders set to on.",
		},
		{
			name:        "update reminders to off",
			parameters:  []string{"reminders", "off"},
			initial:     gitlab.UserSettings{DailyReminder: true},
			expected:    gitlab.UserSettings{DailyReminder: false},
			expectedMsg: "Settings updated: reminders set to off.",
		},
	}

	for _, tc := range updateTests {
		t.Run(tc.name, func(t *testing.T) {
			p, msg, api := setupSettingsCommandTest(t)
			info := &gitlab.UserInfo{
				UserID:         "test_user_id",
				GitlabUsername: "gitlab_user",
				GitlabUserID:   12345,
				Settings:       &tc.initial,
			}

			res, err := p.handleSettings(context.Background(), args, tc.parameters, info)
			assert.Nil(t, err)
			assert.NotNil(t, res)
			assert.Equal(t, tc.expectedMsg, *msg)
			assert.Equal(t, tc.expected, *info.Settings)
			if tc.assertMocks != nil {
				tc.assertMocks(t, api)
			}
		})
	}
}
