// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/xanzy/go-gitlab"
)

// maxPermalinkReplacements sets the maximum limit to the number of
// permalink replacements that can be performed on a single message.
const maxPermalinkReplacements = 10

const permalinkReqTimeout = 5 * time.Second

// maxPreviewLines sets the maximum number of preview lines that will be shown
// while replacing a permalink.
const maxPreviewLines = 10

// permalinkLineContext shows the number of lines before and after to show
// if the link points to a single line.
const permalinkLineContext = 3

// replacement holds necessary info to replace GitLab permalinks
// in messages with a code preview block.
type replacement struct {
	index         int    // Index of the permalink in the string
	word          string // The permalink
	permalinkData permalinkInfo
}

type permalinkInfo struct { // Holds the necessary metadata of a permalink
	haswww string
	commit string
	user   string
	repo   string
	path   string
	line   string
}

// getPermalinkReplacements returns the permalink replacements that need to be performed
// on a message. The returned slice is sorted by the index in ascending order.
func (p *Plugin) getPermalinkReplacements(msg string) []replacement {
	permalinkRegex := p.getPermalinkRegex()
	if permalinkRegex == nil {
		return nil
	}

	// Find the permalinks from the msg using a regex
	matches := permalinkRegex.FindAllStringSubmatch(msg, -1)
	indices := permalinkRegex.FindAllStringIndex(msg, -1)
	var replacements []replacement
	for i, m := range matches {
		// Have a limit on the number of replacements to do
		if i > maxPermalinkReplacements {
			break
		}
		word := m[0]
		index := indices[i][0]
		r := replacement{
			index: index,
			word:  word,
		}
		// Ignore if the word is inside a link
		if isInsideLink(msg, index) {
			continue
		}
		// Populate the permalinkInfo with the extracted groups of the regex
		for j, name := range permalinkRegex.SubexpNames() {
			if j == 0 {
				continue
			}
			switch name {
			case "haswww":
				r.permalinkData.haswww = m[j]
			case "user":
				r.permalinkData.user = m[j]
			case "repo":
				r.permalinkData.repo = m[j]
			case "commit":
				r.permalinkData.commit = m[j]
			case "path":
				r.permalinkData.path = m[j]
			case "line":
				r.permalinkData.line = m[j]
			}
		}
		replacements = append(replacements, r)
	}
	return replacements
}

// processReplacement processes a single replacement and stores the resulting markdown at the given index of the given array. Multiple goroutines are executing this function but all the goroutines concurrently modify unique indices of the given array, and concurrently modifying unique slice elements is not racy.
func (p *Plugin) processReplacement(r replacement, glClient *gitlab.Client, wg *sync.WaitGroup, markdownForPermalink []string, index int) {
	defer wg.Done()

	// Get the file contents
	opts := gitlab.GetFileOptions{
		Ref: &r.permalinkData.commit,
	}
	projectPath := fmt.Sprintf("%s/%s", r.permalinkData.user, r.permalinkData.repo)

	// Skip previews for projects outside the configured GitLab group.
	if err := p.isNamespaceAllowed(projectPath); err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), permalinkReqTimeout)
	defer cancel()

	// Check if the project is public
	if p.getConfiguration().EnableCodePreview == "public" {
		repo, _, err := glClient.Projects.GetProject(projectPath, &gitlab.GetProjectOptions{}, gitlab.WithContext(ctx))
		if err != nil {
			p.API.LogError("Error while fetching project information", "error", err.Error())
			return
		}

		if repo.Visibility != gitlab.PublicVisibility {
			return
		}
	}

	file, _, err := glClient.RepositoryFiles.GetFile(projectPath, r.permalinkData.path, &opts, gitlab.WithContext(ctx))
	if err != nil {
		p.API.LogDebug("Error while fetching file contents", "error", err.Error(), "path", r.permalinkData.path)
		return
	}
	// If this is not a file, ignore.
	if file == nil {
		p.API.LogWarn("Permalink is not a file", "file", r.permalinkData.path)
		return
	}

	decoded, err := base64.StdEncoding.DecodeString(file.Content)
	if err != nil {
		p.API.LogDebug("Error while decoding file contents", "error", err.Error(), "path", r.permalinkData.path)
		return
	}
	// Get the required lines.
	start, end := getLineNumbers(r.permalinkData.line)
	// Bad anchor tag, ignore.
	if start == -1 || end == -1 {
		return
	}

	isTruncated := false
	if end-start > maxPreviewLines {
		end = start + maxPreviewLines
		isTruncated = true
	}

	lines, err := filterLines(string(decoded), start, end)
	if err != nil {
		p.API.LogDebug("Error while filtering lines", "error", err.Error(), "path", r.permalinkData.path)
	}

	if lines == "" {
		p.API.LogDebug("Line numbers out of range. Skipping.", "file", r.permalinkData.path, "start", start, "end", end)
		return
	}

	markdownForPermalink[index] = getCodeMarkdown(r.permalinkData.user, r.permalinkData.repo, r.permalinkData.path, r.word, lines, isTruncated)
}

// makeReplacements performs the given replacements on the msg and returns
// the new msg. The replacements slice needs to be sorted by the index in ascending order.
// Ref: mattermost plugin github (https://github.com/mattermost/mattermost-plugin-github/blob/fcc50523c17c2670cb595a8038864a8a7f7fd1e5/server/plugin/permalinks.go#L90)
func (p *Plugin) makeReplacements(msg string, replacements []replacement, glClient *gitlab.Client) string {
	// Iterating the slice in reverse to preserve the replacement indices.
	wg := new(sync.WaitGroup)
	markdownForPermalink := make([]string, len(replacements))
	for i, replacement := range slices.Backward(replacements) {
		wg.Add(1)
		go p.processReplacement(replacement, glClient, wg, markdownForPermalink, i)
	}
	wg.Wait()
	for i, r := range slices.Backward(replacements) {
		if markdownForPermalink[i] != "" {
			// Replace word in msg starting from r.index only once.
			msg = msg[:r.index] + strings.Replace(msg[r.index:], r.word, markdownForPermalink[i], 1)
		}
	}
	return msg
}
