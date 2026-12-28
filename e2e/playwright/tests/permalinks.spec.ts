// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {expect, test} from '@mattermost/playwright-lib';

import {uniquePath} from '../support/gitlab_api';
import {createSandbox, destroySandbox, type Sandbox} from '../support/sandbox';
import {ensureConnected, postWithText} from '../support/ui';

// The code-preview feature (MessageWillBePosted) expands GitLab blob permalinks in a
// post into an inline code block. EnableCodePreview defaults to "public", so the
// project has to be public.
test.describe('code preview permalinks', () => {
    let sandbox: Sandbox;

    test.beforeEach(async () => {
        sandbox = await createSandbox('owner', 'public');
    });

    test.afterEach(async () => {
        await destroySandbox(sandbox);
    });

    /**
     * @objective Verify a GitLab blob permalink in a post is expanded into an inline code preview
     *
     * @precondition
     * A new public project the connected user owns has a file to preview
     */
    test('expands a GitLab blob permalink into a code preview', {tag: '@gitlab_plugin'}, async ({pw}) => {
        const {root, project} = sandbox;
        const branch = project.default_branch;
        const fileName = `${uniquePath('preview')}.md`;
        const previewLine = `preview line ${uniquePath('')}`;

        // # Commit a file whose contents the preview should show
        await root.commitFile(project.id, branch, fileName, `${previewLine}\nsecond line\n`, 'Add preview file');

        // # Post a blob permalink pointing at the first line of the file
        const channelsPage = await ensureConnected(pw);
        const permalink = `${project.web_url}/-/blob/${branch}/${fileName}#L1`;
        await channelsPage.centerView.postMessage(permalink);

        // * Verify the post is replaced with a code preview of the referenced line
        await expect(postWithText(channelsPage.page, previewLine).container).toBeVisible();
    });
});
