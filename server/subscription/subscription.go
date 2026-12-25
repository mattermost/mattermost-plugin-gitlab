// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package subscription

import (
	"strconv"
	"strings"

	"github.com/pkg/errors"
)

// subscriptionFeatureOrder is the stable list behind `*` on subscriptions add.
// Label filters stay out: a label name belongs to one project.
var subscriptionFeatureOrder = []string{
	"merges",
	"issues",
	"confidential_issues",
	"jobs",
	"pushes",
	"issue_comments",
	"merge_request_comments",
	"merge_request_assigns",
	"issue_assigns",
	"pipeline",
	"tag",
	"pull_reviews",
	"deployments",
	"releases",
	// notify marks a subscription that can receive CI posts. No GitLab hook handler reads it.
	"notify",
}

var allFeatures = func() map[string]bool {
	features := make(map[string]bool, len(subscriptionFeatureOrder))
	for _, feature := range subscriptionFeatureOrder {
		features[feature] = true
	}
	return features
}()

// AllFeaturesList is every subscription feature, comma-separated, in help order.
func AllFeaturesList() string {
	return strings.Join(subscriptionFeatureOrder, ",")
}

// NormalizeFeatures turns `*` into every feature and drops spaces around commas.
// `*` has to expand before the subscription is stored, or HasFeature("notify") stays false and the popup never opens.
func NormalizeFeatures(features string) string {
	if strings.TrimSpace(features) == "*" {
		return AllFeaturesList()
	}
	parts := strings.Split(features, ",")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, ",")
}

type Subscription struct {
	ChannelID  string
	CreatorID  string
	Features   string
	Repository string
	// FeatureTemplates holds one {{key}} template per feature. Empty means the hardcoded card.
	FeatureTemplates map[string]string `json:"FeatureTemplates,omitempty"`
	// NotifyMessages is the titled wording a CI job selects by name on the webhook.
	NotifyMessages []JobMessage `json:"NotifyMessages,omitempty"`
}

// JobMessage is one titled notify template. The title is what the job sends in message.
type JobMessage struct {
	Title    string `json:"title"`
	Template string `json:"template"`
}

// extractLabels scans a comma-separated feature string for any tokens
// prefixed with `label:`, unquotes them, and returns all non-empty labels.
// Valid input examples include:
//
//	label:"bug"
//	label: "test label"
//	label: " with leading space"
//	label: "with trailing space "
//
// Valid input pattern
//
//	label:"bug",label: " with spaces ",label: "test label"
func extractLabels(features string) ([]string, error) {
	labels := []string{}
	for t := range strings.SplitSeq(features, ",") {
		t = strings.TrimSpace(t)
		raw, found := strings.CutPrefix(t, "label:")
		if found {
			raw = strings.TrimSpace(raw)
			unquoted, err := strconv.Unquote(raw)
			if err != nil {
				return nil, errors.New(`each label must be wrapped in quotes, e.g. label:"bug"`)
			}
			if unquoted != "" {
				labels = append(labels, unquoted)
			}
		}
	}
	return labels, nil
}

func New(channelID, creatorID, features, repository string) (*Subscription, error) {
	// Validate label format ― allow any number of label tokens, but each must be quoted
	if strings.Contains(features, "label:") {
		labels, err := extractLabels(features)
		if err != nil {
			return nil, err
		}
		if len(labels) > 0 && !strings.Contains(features, "merges") && !strings.Contains(features, "issues") {
			return nil, errors.New("label filters require 'merges' or 'issues' feature")
		}
	}

	badFeatures := make([]string, 0)
	for feature := range strings.SplitSeq(features, ",") {
		feature = strings.TrimSpace(feature)
		if feature == "" {
			continue
		}
		if _, ok := allFeatures[feature]; !strings.HasPrefix(feature, "label:") && !ok {
			badFeatures = append(badFeatures, feature)
		}
	}

	if len(badFeatures) > 0 {
		return nil, errors.Errorf("unknown features %s", strings.Join(badFeatures, ","))
	}
	return &Subscription{
		ChannelID:  channelID,
		CreatorID:  creatorID,
		Features:   features,
		Repository: repository,
	}, nil
}

func (s *Subscription) Merges() bool {
	return strings.Contains(s.Features, "merges")
}

func (s *Subscription) Jobs() bool {
	return strings.Contains(s.Features, "jobs")
}

func (s *Subscription) Issues() bool {
	return strings.Contains(s.Features, "issues")
}

func (s *Subscription) ConfidentialIssues() bool {
	return strings.Contains(s.Features, "confidential_issues")
}

func (s *Subscription) Pushes() bool {
	return strings.Contains(s.Features, "pushes")
}

func (s *Subscription) IssueComments() bool {
	return strings.Contains(s.Features, "issue_comments")
}

func (s *Subscription) MergeRequestComments() bool {
	return strings.Contains(s.Features, "merge_request_comments")
}

func (s *Subscription) Pipeline() bool {
	return strings.Contains(s.Features, "pipeline")
}

func (s *Subscription) Tag() bool {
	return strings.Contains(s.Features, "tag")
}

func (s *Subscription) PullReviews() bool {
	return strings.Contains(s.Features, "pull_reviews")
}

func (s *Subscription) Labels() ([]string, error) {
	labels, err := extractLabels(s.Features)
	return labels, err
}

func (s *Subscription) Releases() bool {
	return strings.Contains(s.Features, "releases")
}

func (s *Subscription) Deployments() bool {
	return strings.Contains(s.Features, "deployments")
}

func (s *Subscription) MergeRequestAssigns() bool {
	return strings.Contains(s.Features, "merge_request_assigns")
}

func (s *Subscription) IssueAssigns() bool {
	return strings.Contains(s.Features, "issue_assigns")
}

func (s *Subscription) Notify() bool {
	return strings.Contains(s.Features, "notify")
}
