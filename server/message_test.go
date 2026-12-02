// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMessageArgsOpensDialogWithoutTemplate(t *testing.T) {
	path, feature, err := parseMessageArgs([]string{"group/proj", "notify"})
	require.NoError(t, err)
	assert.Equal(t, "group/proj", path)
	assert.Equal(t, "notify", feature)
}

func TestParseMessageArgsIgnoresATemplateArgument(t *testing.T) {
	path, feature, err := parseMessageArgs([]string{"group/proj", "notify", "\"{{text}}\""})
	require.NoError(t, err)
	assert.Equal(t, "group/proj", path)
	assert.Equal(t, "notify", feature)
}
