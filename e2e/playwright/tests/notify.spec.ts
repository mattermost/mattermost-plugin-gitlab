// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {expect, test, testConfig, type ChannelsPage} from '@mattermost/playwright-lib';
import type {Page} from '@playwright/test';

import {PLUGIN_ID} from '../support/constants';
import {setNotifyEnabled} from '../support/plugin';
import {createSandbox, destroySandbox} from '../support/sandbox';
import {ensureConnected, expectPost, openBotDirectMessage, runCommandExpecting, safeUnsubscribe} from '../support/ui';

const DISABLED = 'Notify posts are turned off. A system admin can turn on Enable Notify Posts in the GitLab plugin settings.';
const DM_REJECTED = 'Notify subscriptions are only available in public and private channels.';

test.describe('notify posts', () => {
    test.afterAll(async () => {
        await setNotifyEnabled(false);
    });

    /**
     * @objective Verify notify help and examples stay readable while the setting is off, and that publishing is refused
     */
    test('shows notify help and refuses publishing while the setting is off', {tag: '@gitlab_plugin'}, async ({pw}) => {
        const channelsPage = await ensureConnected(pw);

        // # Run the help, examples, and add commands before an admin turns the setting on
        // * Verify help and examples explain the command, and add is refused
        await runCommandExpecting(channelsPage, '/gitlab notify help', 'Enable Notify Posts');
        await runCommandExpecting(channelsPage, '/gitlab subscriptions examples notify', '/gitlab notify add owner/repo');
        await runCommandExpecting(channelsPage, '/gitlab notify', 'Invalid notify command. Available commands are add and help');
        await runCommandExpecting(channelsPage, '/gitlab notify add nowhere/repo', DISABLED);
    });

    /**
     * @objective Verify a channel can subscribe, publish the CI variables, and receive a job post
     *
     * @precondition
     * Enable Notify Posts is turned on for this test and turned off again afterwards
     */
    test('publishes notify variables and posts a CI report in the channel', {tag: '@gitlab_plugin'}, async ({pw}) => {
        await setNotifyEnabled(true);
        const sandbox = await createSandbox();
        let channelsPage: ChannelsPage | undefined;
        try {
            channelsPage = await ensureConnected(pw);
            const page = channelsPage.page;

            // # Subscribe the channel. The owner is above Reporter, so the message editor opens.
            await runCommandExpecting(channelsPage, `/gitlab subscriptions add ${sandbox.path} notify`, `Successfully subscribed to ${sandbox.path}`);
            await dismissMessageDialog(page);

            // # Publish the CI variables. This does not create a GitLab hook.
            await runCommandExpecting(channelsPage, `/gitlab notify add ${sandbox.path}`, `Notify CI variables set for ${sandbox.path}`);

            // # Read the token GitLab stored and POST the same body a job would send
            const variable = await sandbox.root.getProjectVariable(sandbox.project.id, 'MATTERMOST_NOTIFY_TOKEN');
            const report = `E2E notify report ${sandbox.project.path}`;
            const response = await fetch(`${testConfig.baseURL.replace(/\/$/, '')}/plugins/${PLUGIN_ID}/webhook`, {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                    'X-Gitlab-Token': variable.value,
                },
                body: JSON.stringify({project: sandbox.path, text: report}),
            });
            expect(response.ok, await response.text()).toBeTruthy();

            // * Verify the GitLab bot posted the report in the channel
            await expectPost(page, report);
        } finally {
            await safeUnsubscribe(channelsPage, sandbox.path);
            await destroySandbox(sandbox);
        }
    });

    /**
     * @objective Verify a direct message cannot subscribe to notify
     *
     * @precondition
     * Enable Notify Posts is on
     */
    test('rejects a notify subscription in a direct message', {tag: '@gitlab_plugin'}, async ({pw}) => {
        await setNotifyEnabled(true);
        const sandbox = await createSandbox();
        let channelsPage: ChannelsPage | undefined;
        try {
            channelsPage = await ensureConnected(pw);

            // # Open a direct message with the GitLab bot and try to subscribe it
            await openBotDirectMessage(channelsPage);

            // * Verify the subscription is refused before it is saved
            await runCommandExpecting(channelsPage, `/gitlab subscriptions add ${sandbox.path} notify`, DM_REJECTED);
        } finally {
            await destroySandbox(sandbox);
        }
    });
});

// The subscriber is above Reporter, so the editor always opens. An open editor blocks the next slash command.
async function dismissMessageDialog(page: Page) {
    // react-bootstrap renders a wrapper and the modal both with role="dialog"; target the modal itself.
    const dialog = page.getByRole('dialog').filter({hasText: 'notify messages for'}).last();
    await expect(dialog).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
}
