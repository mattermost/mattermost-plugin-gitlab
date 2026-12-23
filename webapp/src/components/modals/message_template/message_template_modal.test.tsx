// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React from 'react';
import '@testing-library/jest-dom';
import {act, fireEvent, render, screen, within} from '@testing-library/react';

import MessageTemplateModal from './message_template_modal';

const mockDispatch = jest.fn();
const mockSave = jest.fn();
let mockModal: Record<string, unknown> = {};

jest.mock('react-redux', () => ({
    useDispatch: () => mockDispatch,
    useSelector: (selector: (state: unknown) => unknown) => selector({}),
}));

jest.mock('src/selectors', () => ({
    getMessageTemplateModal: () => mockModal,
}));

jest.mock('src/actions', () => ({
    closeMessageTemplateModal: () => ({type: 'close'}),
    saveMessageTemplate: (payload: unknown) => () => mockSave(payload),
}));

const notifyModal = (messages: {title: string; template: string}[] = []) => ({
    visible: true,
    channelId: 'channel1',
    path: 'owner/repo',
    feature: 'notify',
    template: '',
    help: '**Example**\n\n```\nTitle: Coverage Report\n```',
    messages: JSON.stringify([{title: 'Default', template: '{{text}}'}, ...messages]),
    defaultTemplate: '{{text}}',
});

// Clicks inside act and waits for the save promise to settle.
async function clickAndSettle(button: HTMLElement) {
    await act(async () => {
        fireEvent.click(button);
    });
}

// Testing Library 9 asks for pseudo-element styles when naming roles, which jsdom does not implement.
const jsdomGetComputedStyle = window.getComputedStyle;
beforeAll(() => {
    window.getComputedStyle = (element: Element) => jsdomGetComputedStyle(element);
});

afterAll(() => {
    window.getComputedStyle = jsdomGetComputedStyle;
});

beforeEach(() => {
    mockDispatch.mockReset();
    mockSave.mockReset().mockResolvedValue({data: {}});
    window.localStorage.clear();
    window.PostUtils = {
        formatText: (text: string) => text,
        messageHtmlToComponent: (html: string) => <pre data-testid='markdown'>{html}</pre>,
    };
});

describe('MessageTemplateModal (notify)', () => {
    test('shows one empty message ready to edit when none are saved', () => {
        mockModal = notifyModal();
        render(<MessageTemplateModal/>);

        expect(screen.getByRole('dialog', {name: 'Notify messages'})).toBeInTheDocument();
        const title = screen.getByLabelText('Title');
        expect(title).toBeVisible();
        expect(title).toHaveValue('');
        expect(screen.getByRole('button', {name: 'Untitled message'})).toHaveAttribute('aria-expanded', 'true');
    });

    test('expands only the first saved message', () => {
        mockModal = notifyModal([
            {title: 'Coverage Report', template: '{{coverage}}'},
            {title: 'Test Report', template: '{{passed}}'},
        ]);
        render(<MessageTemplateModal/>);

        expect(screen.getByRole('button', {name: 'Coverage Report'})).toHaveAttribute('aria-expanded', 'true');
        expect(screen.getByRole('button', {name: 'Test Report'})).toHaveAttribute('aria-expanded', 'false');
    });

    test('the guide is collapsed behind a disclosure and renders markdown', () => {
        mockModal = notifyModal();
        render(<MessageTemplateModal/>);

        const toggle = screen.getByRole('button', {name: 'Show guide and example'});
        expect(toggle).toHaveAttribute('aria-expanded', 'false');
        expect(screen.queryByTestId('markdown')).not.toBeInTheDocument();

        fireEvent.click(toggle);
        expect(screen.getByRole('button', {name: 'Hide guide and example'})).toHaveAttribute('aria-expanded', 'true');
        expect(screen.getByTestId('markdown')).toHaveTextContent('Title: Coverage Report');
    });

    test('saving an untouched dialog sends only the Default message', async () => {
        mockModal = notifyModal();
        render(<MessageTemplateModal/>);

        await clickAndSettle(screen.getByRole('button', {name: 'Save'}));

        expect(mockSave).toHaveBeenCalledWith(expect.objectContaining({
            clear: false,
            messages: [{title: 'Default', template: '{{text}}'}],
        }));
        expect(mockDispatch).toHaveBeenCalledWith({type: 'close'});
    });

    test('shows field errors instead of saving an invalid message', async () => {
        mockModal = notifyModal();
        render(<MessageTemplateModal/>);

        fireEvent.change(screen.getByLabelText('Message'), {target: {value: '{{coverage}}'}});
        await clickAndSettle(screen.getByRole('button', {name: 'Save'}));

        expect(mockSave).not.toHaveBeenCalled();
        expect(screen.getByText(/Add a title/)).toBeInTheDocument();
    });

    test('removing everything needs a confirmation', async () => {
        mockModal = notifyModal([{title: 'Coverage Report', template: '{{coverage}}'}]);
        render(<MessageTemplateModal/>);

        fireEvent.click(screen.getByRole('button', {name: 'Remove all messages'}));
        expect(mockSave).not.toHaveBeenCalled();

        const confirm = screen.getByRole('group', {name: 'Remove all messages'});
        await clickAndSettle(within(confirm).getByRole('button', {name: 'Remove all'}));
        expect(mockSave).toHaveBeenCalledWith(expect.objectContaining({clear: true, messages: []}));
    });

    test('shows the server error in an alert', async () => {
        mockSave.mockResolvedValue({error: {message: 'subscription does not include notify'}});
        mockModal = notifyModal([{title: 'Coverage Report', template: '{{coverage}}'}]);
        render(<MessageTemplateModal/>);

        await clickAndSettle(screen.getByRole('button', {name: 'Save'}));

        expect(screen.getByRole('alert')).toHaveTextContent('subscription does not include notify');
        expect(mockDispatch).not.toHaveBeenCalled();
    });

    test('inserts a suggested value at the cursor', () => {
        mockModal = notifyModal([{title: 'Coverage Report', template: 'Coverage {{coverage}}'}]);
        render(<MessageTemplateModal/>);

        const message = screen.getByLabelText('Message') as HTMLTextAreaElement;
        message.setSelectionRange(message.value.length, message.value.length);
        fireEvent.click(screen.getByRole('button', {name: 'Insert {{commit}}'}));
        expect(message).toHaveValue('Coverage {{coverage}}{{commit}}');
    });
});

describe('MessageTemplateModal (single template)', () => {
    test('edits one template and shows the help as markdown', async () => {
        mockModal = {
            ...notifyModal(),
            feature: 'pipeline',
            template: 'Pipeline {{status}}',
            help: '**Keys**: `status`',
            messages: '',
        };
        render(<MessageTemplateModal/>);

        expect(screen.getByRole('dialog', {name: 'Pipeline message'})).toBeInTheDocument();
        expect(screen.getByTestId('markdown')).toHaveTextContent('**Keys**: `status`');

        await clickAndSettle(screen.getByRole('button', {name: 'Save'}));
        expect(mockSave).toHaveBeenCalledWith(expect.objectContaining({
            feature: 'pipeline',
            template: 'Pipeline {{status}}',
            clear: false,
        }));
    });
});
