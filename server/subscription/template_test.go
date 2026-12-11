// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package subscription

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateTemplateRejectsUnknownKey(t *testing.T) {
	err := ValidateTemplate(TemplatePipeline, "{{icon}} {{not_a_field}}")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not_a_field")

	require.NoError(t, ValidateTemplate(TemplatePipeline, "{{icon}} **{{status}}** {{ref}}"))
	require.Error(t, ValidateTemplate(TemplateReleases, "{{user}}"))
	require.Error(t, ValidateTemplate("pushes", "{{icon}}"))
	require.Error(t, ValidateTemplate(TemplatePipeline, "hello @channel"))
}

func TestRenderSubstitutesKeys(t *testing.T) {
	got := Render("{{icon}} {{job_name}} on {{ref}}", map[string]string{
		"icon":     ":rocket:",
		"job_name": "notify-test",
		"ref":      "main",
	})
	assert.Equal(t, ":rocket: notify-test on main", got)
}

func TestTemplatesForFeaturesDropsRemovedFeature(t *testing.T) {
	kept := TemplatesForFeatures(map[string]string{
		TemplatePipeline:    "{{status}}",
		TemplateDeployments: "{{status}}",
	}, "pipeline,notify")
	assert.Equal(t, map[string]string{TemplatePipeline: "{{status}}"}, kept)
}

func TestWithDefaultJobMessageStaysFirst(t *testing.T) {
	got := WithDefaultJobMessage([]JobMessage{
		{Title: "pages", Template: "{{job_name}}"},
		{Title: "Default", Template: "{{build_status}}"},
	}, "", DefaultTemplate(TemplateNotify))
	require.Len(t, got, 2)
	assert.Equal(t, DefaultJobMessageTitle, got[0].Title)
	assert.Equal(t, "{{build_status}}", got[0].Template)
	assert.Equal(t, "pages", got[1].Title)

	fresh := (&Subscription{}).NotifyMessagesForEdit()
	require.Len(t, fresh, 1)
	assert.Equal(t, DefaultJobMessageTitle, fresh[0].Title)
	assert.Equal(t, DefaultTemplate(TemplateNotify), fresh[0].Template)
}

func TestValidateNotifyMessagesRequiresUniqueTitles(t *testing.T) {
	err := ValidateNotifyMessages([]JobMessage{
		{Title: "Coverage Report", Template: "{{coverage}}"},
		{Title: "Coverage Report", Template: "{{text}}"},
	})
	require.Error(t, err)
	require.NoError(t, ValidateNotifyMessages([]JobMessage{
		{Title: "Coverage Report", Template: "{{coverage}}"},
		{Title: "Test Report", Template: "{{passed}} passed"},
	}))
}

func TestDefaultTemplateUsesOnlyKnownKeys(t *testing.T) {
	for _, feature := range []string{TemplatePipeline, TemplateDeployments, TemplateReleases} {
		require.NoError(t, ValidateTemplate(feature, DefaultTemplate(feature)))
		assert.NotEmpty(t, TemplateHelp(feature))
	}
	require.NoError(t, ValidateNotifyMessages([]JobMessage{{Title: DefaultJobMessageTitle, Template: DefaultTemplate(TemplateNotify)}}))
	assert.NotEmpty(t, TemplateHelp(TemplateNotify))
}

func TestTemplateHelpIsMarkdown(t *testing.T) {
	assert.Contains(t, TemplateHelp(TemplatePipeline), "`pipeline_url`")

	help := TemplateHelp(TemplateNotify)
	assert.Contains(t, help, "```\nTitle: Coverage Report\nMessage:\n### Coverage {{coverage}}\n**Package**: {{package}}\n```")
	assert.Contains(t, help, "`/gitlab subscriptions examples notify`")
	assert.NotContains(t, help, "/gitlab notify examples")
}
