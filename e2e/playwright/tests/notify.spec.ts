// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {expect, test, testConfig, type ChannelsPage} from '@mattermost/playwright-lib';

import {PLUGIN_ID} from '../support/constants';
import {setNotifyEnabled} from '../support/plugin';
import {createSandbox, destroySandbox} from '../support/sandbox';
import {ensureConnected, expectPost, openBotDirectMessage, runCommandExpecting, safeUnsubscribe} from '../support/ui';

const DISABLED = 'Notify posts are turned off. A system admin can turn on Enable Notify Posts in the GitLab plugin settings.';
const DM_REJECTED = 'Notify subscriptions are only available in public and private channels.';
const COVERAGE_TITLE = 'Coverage Report';
const COVERAGE_TEMPLATE = '### Coverage {{coverage}}\n**Package**: {{package}}';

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

            // * Verify the editor opens with one empty message, and refuses to save it without a title
            const dialog = page.getByRole('dialog', {name: 'Notify messages'});
            await expect(dialog).toBeVisible();
            await expect(dialog.getByLabel('Title', {exact: true})).toHaveValue('');
            await dialog.getByLabel('Message', {exact: true}).fill(COVERAGE_TEMPLATE);
            await dialog.getByRole('button', {name: 'Save'}).click();
            await expect(dialog.getByText('Add a title. CI jobs pick this message by its title.')).toBeVisible();
            await expect(dialog).toBeVisible();

            // # Name the message and save it
            await dialog.getByLabel('Title', {exact: true}).fill(COVERAGE_TITLE);
            await dialog.getByRole('button', {name: 'Save'}).click();
            await expect(dialog).toBeHidden();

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

            // # POST the body a job sends to use the saved message
            const templated = await fetch(`${testConfig.baseURL.replace(/\/$/, '')}/plugins/${PLUGIN_ID}/webhook`, {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                    'X-Gitlab-Token': variable.value,
                },
                body: JSON.stringify({
                    project: sandbox.path,
                    message: COVERAGE_TITLE,
                    values: {coverage: '87.5%', package: sandbox.project.path},
                }),
            });
            expect(templated.ok, await templated.text()).toBeTruthy();

            // * Verify the post uses the saved template with the values filled in
            await expectPost(page, 'Coverage 87.5%', `Package: ${sandbox.project.path}`);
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
