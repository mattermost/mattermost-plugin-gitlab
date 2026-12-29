// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/pkg/errors"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

const (
	SubscriptionsKey = "subscriptions"
)

// errNoSubscriptionChange tells the atomic writer to leave the record alone.
var errNoSubscriptionChange = errors.New("subscription unchanged")

type Subscriptions struct {
	Repositories map[string][]*subscription.Subscription
}

func (p *Plugin) Subscribe(info *gitlab.UserInfo, namespace, project, channelID, features string) (*Subscriptions, error) {
	if err := p.isNamespaceAllowed(namespace); err != nil {
		return nil, err
	}

	fullPath := fullPathFromNamespaceAndProject(namespace, project)
	sub, err := subscription.New(channelID, info.UserID, features, fullPath)
	if err != nil {
		return nil, err
	}

	subs, err := p.AddSubscription(fullPath, sub)
	if err != nil {
		return nil, err
	}

	p.emitSubscriptionEvent(eventSubscriptionCreated, info.UserID, channelID, fullPath, features)
	return subs, nil
}

func (p *Plugin) GetSubscriptionsByChannel(channelID string) ([]*subscription.Subscription, error) {
	subs, err := p.GetSubscriptions()
	if err != nil {
		return nil, err
	}

	return filterSubscriptionsByChannel(subs, channelID), nil
}

func filterSubscriptionsByChannel(subs *Subscriptions, channelID string) []*subscription.Subscription {
	var filteredSubs []*subscription.Subscription

	for _, v := range subs.Repositories {
		for _, s := range v {
			if s.ChannelID == channelID {
				filteredSubs = append(filteredSubs, s)
			}
		}
	}

	return filteredSubs
}

func cloneSubscription(sub *subscription.Subscription) *subscription.Subscription {
	if sub == nil {
		return nil
	}
	clone := *sub
	clone.FeatureTemplates = maps.Clone(sub.FeatureTemplates)
	if sub.NotifyMessages != nil {
		clone.NotifyMessages = append([]subscription.JobMessage(nil), sub.NotifyMessages...)
	}
	return &clone
}

func (p *Plugin) AddSubscription(fullPath string, sub *subscription.Subscription) (*Subscriptions, error) {
	removedNotify := false
	subs, err := p.updateSubscriptions(func(subs *Subscriptions) error {
		// Reset on every attempt. A failed compare-and-set retries this callback.
		removedNotify = false
		// Copy on every attempt. The compare-and-set retries this callback, and the
		// caller's subscription must stay unchanged so inheritance is read from the latest record.
		fresh := cloneSubscription(sub)
		repoSubs := subs.Repositories[fullPath]
		if repoSubs == nil {
			repoSubs = []*subscription.Subscription{fresh}
		} else {
			exists := false
			for index, s := range repoSubs {
				if s.ChannelID == fresh.ChannelID {
					if s.HasFeature(subscription.TemplateNotify) && !fresh.HasFeature(subscription.TemplateNotify) {
						removedNotify = true
					}
					if len(fresh.FeatureTemplates) == 0 {
						fresh.FeatureTemplates = subscription.TemplatesForFeatures(s.FeatureTemplates, fresh.Features)
					}
					if len(fresh.NotifyMessages) == 0 && fresh.HasFeature(subscription.TemplateNotify) {
						fresh.NotifyMessages = s.NotifyMessages
					}
					if !fresh.HasFeature(subscription.TemplateNotify) {
						fresh.NotifyMessages = nil
					}
					repoSubs[index] = fresh
					exists = true
					break
				}
			}

			if !exists {
				repoSubs = append(repoSubs, fresh)
			}
		}

		subs.Repositories[fullPath] = repoSubs
		return nil
	})
	if err != nil {
		return subs, err
	}
	if removedNotify {
		p.revokeUnusedNotifyCredentials(fullPath)
	}
	return subs, nil
}

func (p *Plugin) GetSubscriptions() (*Subscriptions, error) {
	var subscriptions *Subscriptions

	err := p.client.KV.Get(SubscriptionsKey, &subscriptions)
	if err != nil {
		p.client.Log.Warn("can't get subscriptions from kvstore", "err", err.Error())
		return nil, err
	}

	if subscriptions == nil {
		subscriptions = &Subscriptions{Repositories: map[string][]*subscription.Subscription{}}
	}

	return subscriptions, nil
}

func subscriptionsFromKV(raw []byte) (*Subscriptions, error) {
	subs := &Subscriptions{Repositories: map[string][]*subscription.Subscription{}}
	if len(raw) == 0 {
		return subs, nil
	}
	if err := json.Unmarshal(raw, &subs); err != nil {
		return nil, err
	}
	if subs == nil {
		return &Subscriptions{Repositories: map[string][]*subscription.Subscription{}}, nil
	}
	if subs.Repositories == nil {
		subs.Repositories = map[string][]*subscription.Subscription{}
	}
	return subs, nil
}

// updateSubscriptions applies one change to the latest subscriptions record.
// A plain read then KV.Set drops a save that lands between the read and the write.
func (p *Plugin) updateSubscriptions(mutate func(*Subscriptions) error) (*Subscriptions, error) {
	var updated *Subscriptions
	err := p.client.KV.SetAtomicWithRetries(SubscriptionsKey, func(oldValue []byte) (any, error) {
		subs, decodeErr := subscriptionsFromKV(oldValue)
		if decodeErr != nil {
			return nil, decodeErr
		}
		updated = subs
		if mutateErr := mutate(subs); mutateErr != nil {
			return nil, mutateErr
		}
		return subs, nil
	})
	if err != nil && !errors.Is(err, errNoSubscriptionChange) {
		p.client.Log.Warn("can't set subscriptions in kvstore", "err", err.Error())
	}
	return updated, err
}

func (p *Plugin) GetSubscribedChannelsForProject(
	ctx context.Context,
	namespace string,
	project string,
	isPublicVisibility bool,
	isConfidential bool,
) []*subscription.Subscription {
	var subsForRepo []*subscription.Subscription

	subs, err := p.GetSubscriptions()
	if err != nil {
		p.client.Log.Warn("can't retrieve subscriptions", "err", err.Error())
		return nil
	}

	// Add subscriptions for the specific repo
	fullPath := fullPathFromNamespaceAndProject(namespace, project)
	if subs.Repositories[fullPath] != nil {
		subsForRepo = append(subsForRepo, subs.Repositories[fullPath]...)
	}

	// Add subscriptions for the namespace
	namespacePath := fullPathFromNamespaceAndProject(namespace, "")
	if namespacePath != fullPath && subs.Repositories[namespacePath] != nil {
		subsForRepo = append(subsForRepo, subs.Repositories[namespacePath]...)
	}

	if len(subsForRepo) == 0 {
		return nil
	}

	subsToReturn := make([]*subscription.Subscription, 0, len(subsForRepo))
	for _, sub := range subsForRepo {
		if (!isPublicVisibility || isConfidential) && !p.permissionToProject(ctx, sub.CreatorID, namespace, project) {
			continue
		}
		subsToReturn = append(subsToReturn, sub)
	}

	return subsToReturn
}

// Unsubscribe deletes the link between namespace/project and channelID.
// Returns true if subscription was found, false otherwise.
func (p *Plugin) Unsubscribe(channelID string, fullPath string) (bool, *Subscriptions, error) {
	if fullPath == "" {
		return false, nil, errors.New("invalid repository")
	}

	removed := false
	removedNotify := false
	subs, err := p.updateSubscriptions(func(current *Subscriptions) error {
		removed = false
		removedNotify = false
		// We don't know whether fullPath is a namespace or project, so we have to check both cases.
		for _, path := range []string{fullPath, fullPath + "/"} {
			pathSubs := current.Repositories[path]
			if pathSubs == nil {
				continue
			}

			pathRemoved := false
			for index, sub := range pathSubs {
				if sub.ChannelID == channelID {
					if sub.Notify() {
						removedNotify = true
					}
					pathSubs = append(pathSubs[:index], pathSubs[index+1:]...)
					pathRemoved = true
					break
				}
			}

			if pathRemoved {
				if len(pathSubs) > 0 {
					current.Repositories[path] = pathSubs
				} else {
					delete(current.Repositories, path)
				}
				removed = true
			}
		}
		if !removed {
			return errNoSubscriptionChange
		}
		return nil
	})
	if errors.Is(err, errNoSubscriptionChange) {
		return false, subs, nil
	}
	if err != nil {
		return false, subs, err
	}
	if removedNotify {
		p.revokeUnusedNotifyCredentials(fullPath)
	}
	return true, subs, nil
}
