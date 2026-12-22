// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import fs from 'node:fs';
import path from 'node:path';

import type {Channel} from '@mattermost/types/channels';
import {chromium, type Page} from '@playwright/test';
import {ChannelsPage, expect, test, TestBrowser, testConfig} from '@mattermost/playwright-lib';

import {loginAdmin, loginRegularUser} from '../support/admin';
import {BOT_USERNAME, PLUGIN_ID, TEAM_NAME} from '../support/constants';
import {loadCredentials} from '../support/credentials';
import {setNotifyEnabled} from '../support/plugin';
import {createSandbox, destroySandbox} from '../support/sandbox';
import {ensureConnected, expectPost, runCommandExpecting, runSlashCommand, safeUnsubscribe} from '../support/ui';

// Writes into docs/images/gitlab-plugin so the guides reference the same files.
const OUTPUT_DIR = path.resolve(__dirname, '../../../docs/images/gitlab-plugin');

const TEST_REPORT_TITLE = 'Test Report';
const TEST_REPORT_TEMPLATE = '### Tests {{passed}} passed, {{failed}} failed\n**Ref**: {{ref}}\n**Job**: {{job_name}}';
const WIZARD_STEP_TIMEOUT = 15000;

async function dismissAnnouncementBanners(page: Page) {
    if (await page.getByRole('dialog').count() > 0) {
        return;
    }
    const closeButtons = page.locator('.announcement-bar__close');
    const count = await closeButtons.count();
    for (let i = 0; i < count; i++) {
        const button = closeButtons.nth(i);
        // eslint-disable-next-line no-await-in-loop
        if (await button.isVisible()) {
            // eslint-disable-next-line no-await-in-loop
            await button.click();
        }
    }
}

async function shot(page: Page, name: string) {
    await dismissAnnouncementBanners(page);
    return page.screenshot({path: path.join(OUTPUT_DIR, `${name}.png`), animations: 'disabled'});
}

async function createFreshChannel(slug: string, includeRegularUser = true) {
    const {client: adminClient} = await loginAdmin();
    const team = await adminClient.getTeamByName(TEAM_NAME);
    const suffix = Date.now().toString(36);
    const channel = await adminClient.createChannel({
        team_id: team.id,
        name: `docs-${slug}-${suffix}`,
        display_name: `GitLab ${slug}`,
        type: 'O',
    } as Channel);

    if (includeRegularUser) {
        try {
            const {user: regularUser} = await loginRegularUser();
            await adminClient.addToChannel(regularUser.id, channel.id);
        } catch (err) {
            try {
                await adminClient.deleteChannel(channel.id);
            } catch {
                // Best-effort rollback if membership setup fails.
            }
            throw err;
        }
    }

    return {
        channel,
        cleanup: async () => {
            try {
                await adminClient.deleteChannel(channel.id);
            } catch {
                // Channel may already have been deleted.
            }
        },
    };
}

test.describe('docs screenshots', () => {
    test.skip(!process.env.DOCS_SCREENSHOTS, 'Set DOCS_SCREENSHOTS=1 to refresh the images in docs/images/gitlab-plugin');

    test.beforeAll(() => {
        fs.mkdirSync(OUTPUT_DIR, {recursive: true});
    });

    test('captures the user and subscription images', async ({pw}) => {
        await setNotifyEnabled(true);
        try {
            const sandbox = await createSandbox();
            try {
                const fresh = await createFreshChannel('guides');
                let channelsPage: ChannelsPage | undefined;
                try {
                    channelsPage = await ensureConnected(pw);
                    await channelsPage.goto(TEAM_NAME, fresh.channel.name);
                    await channelsPage.toBeVisible();
                    const page = channelsPage.page;
                    await dismissAnnouncementBanners(page);

                    await runCommandExpecting(channelsPage, '/gitlab disconnect', 'Disconnected your GitLab account.');
                    await runCommandExpecting(channelsPage, '/gitlab connect', 'Click here to link your GitLab account');
                    await shot(page, 'user-connect-link');
                    channelsPage = await ensureConnected(pw);
                    await channelsPage.goto(TEAM_NAME, fresh.channel.name);
                    await channelsPage.toBeVisible();

                    await runCommandExpecting(channelsPage, '/gitlab me', 'GitLab');
                    await shot(channelsPage.page, 'user-me-connected');

                    await runCommandExpecting(channelsPage, '/gitlab todo', 'To-Do list');
                    await shot(channelsPage.page, 'user-todo-command');

                    await runCommandExpecting(channelsPage, '/gitlab subscriptions help', 'What each feature posts');
                    await shot(channelsPage.page, 'subscriptions-help');

                    await runCommandExpecting(channelsPage, `/gitlab subscriptions add ${sandbox.path} merges,issues,pipeline`, `Successfully subscribed to ${sandbox.path}`);
                    await shot(channelsPage.page, 'subscriptions-add-response');

                    await runCommandExpecting(channelsPage, '/gitlab subscriptions list', sandbox.path);
                    await shot(channelsPage.page, 'subscriptions-list');

                    await runCommandExpecting(channelsPage, `/gitlab webhook add ${sandbox.path}`, 'Webhook Created');
                    await shot(channelsPage.page, 'webhook-add-response');
                } finally {
                    await safeUnsubscribe(channelsPage, sandbox.path);
                    await fresh.cleanup();
                }
            } finally {
                await destroySandbox(sandbox);
            }
        } finally {
            await setNotifyEnabled(false);
        }
    });

    test('captures the CI notify images', async ({pw}) => {
        await setNotifyEnabled(true);
        try {
            const sandbox = await createSandbox();
            try {
                const fresh = await createFreshChannel('notify');
                let channelsPage: ChannelsPage | undefined;
                try {
                    channelsPage = await ensureConnected(pw);
                    await channelsPage.goto(TEAM_NAME, fresh.channel.name);
                    await channelsPage.toBeVisible();
                    const page = channelsPage.page;
                    await dismissAnnouncementBanners(page);

                    await runCommandExpecting(channelsPage, `/gitlab subscriptions add ${sandbox.path} notify`, `Successfully subscribed to ${sandbox.path}`);
                    const dialog = page.getByRole('dialog').filter({hasText: `notify messages for ${sandbox.path}`});
                    await expect(dialog).toBeVisible();
                    await shot(page, 'notify-message-editor');

                    await dialog.getByRole('button', {name: '+ Add message'}).click();
                    await dialog.getByLabel('Title', {exact: true}).fill(TEST_REPORT_TITLE);
                    await dialog.getByLabel('Message', {exact: true}).fill(TEST_REPORT_TEMPLATE);
                    await shot(page, 'notify-message-editor-custom-title');
                    await dialog.getByRole('button', {name: 'Save'}).click();
                    await expect(dialog).toBeHidden();

                    await runCommandExpecting(channelsPage, `/gitlab notify add ${sandbox.path}`, `Notify CI variables set for ${sandbox.path}`);
                    await shot(page, 'notify-add-confirmation');

                    const variable = await sandbox.root.getProjectVariable(sandbox.project.id, 'MATTERMOST_NOTIFY_TOKEN');
                    const report = `Test report for ${sandbox.project.path}`;
                    const response = await fetch(`${testConfig.baseURL.replace(/\/$/, '')}/plugins/${PLUGIN_ID}/webhook`, {
                        method: 'POST',
                        headers: {
                            'Content-Type': 'application/json',
                            'X-Gitlab-Token': variable.value,
                        },
                        body: JSON.stringify({
                            project: sandbox.path,
                            message: TEST_REPORT_TITLE,
                            values: {passed: '42', failed: '0', ref: 'main', job_name: 'unit-test', attachment_text: report},
                        }),
                    });
                    expect(response.ok, await response.text()).toBeTruthy();
                    await expectPost(page, 'Tests 42 passed, 0 failed');
                    await shot(page, 'notify-channel-post');
                } finally {
                    await safeUnsubscribe(channelsPage, sandbox.path);
                    await fresh.cleanup();
                }
            } finally {
                await destroySandbox(sandbox);
            }
        } finally {
            await setNotifyEnabled(false);
        }
    });

    test('captures the admin images', async () => {
        const credentials = loadCredentials();
        const {user} = await loginAdmin();
        const fresh = await createFreshChannel('admin', false);
        try {
            const browser = await chromium.launch({headless: testConfig.headless});
            try {
                const {page} = await new TestBrowser(browser).login(user);
                const channelsPage = new ChannelsPage(page);

                // The plugin settings route redirects to About when opened by URL, so go through Plugin Management.
                await page.goto(`${testConfig.baseURL}/admin_console/plugins/plugin_management`);
                await page.getByRole('link', {name: 'GitLab', exact: true}).first().click();
                await page.getByText('GitLab URL', {exact: false}).first().waitFor({state: 'visible'});
                await shot(page, 'admin-system-console-plugin-settings');

                await page.goto(`${testConfig.baseURL}/${TEAM_NAME}/messages/@${BOT_USERNAME}`);
                await channelsPage.toBeVisible();
                // Answer No to "Are you using gitlab.com?" and submit the self-managed URL so the wizard posts
                // the "Register an OAuth Application in GitLab" instructions with Redirect URI and scopes visible.
                await runSlashCommand(channelsPage, '/gitlab setup oauth');
                await channelsPage.centerView.waitUntilLastPostContains('Are you using gitlab.com?', WIZARD_STEP_TIMEOUT);
                const promptPost = await channelsPage.centerView.getLastPost();
                await promptPost.container.getByRole('button', {name: 'No', exact: true}).click();

                const dialog = page.getByRole('dialog');
                await expect(dialog).toBeVisible();
                await dialog.getByPlaceholder('Enter GitLab URL').fill(credentials.gitlab_url);
                await dialog.getByRole('button', {name: 'Save & continue'}).click();
                await expect(dialog).toBeHidden();

                await channelsPage.centerView.waitUntilLastPostContains('Register an OAuth Application in GitLab', WIZARD_STEP_TIMEOUT);
                await shot(page, 'admin-setup-oauth-wizard');

                await channelsPage.goto(TEAM_NAME, fresh.channel.name);
                await channelsPage.toBeVisible();
                await runCommandExpecting(channelsPage, '/gitlab instance list', 'Installed GitLab Instances');
                await shot(page, 'admin-instance-list');
            } finally {
                await browser.close();
            }
        } finally {
            await fresh.cleanup();
        }
    });
});
