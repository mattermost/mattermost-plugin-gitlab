// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {JobMessageDraft} from 'src/types';

// Limits mirror server/subscription/template.go so mistakes show before saving.
export const DEFAULT_TITLE = 'Default';
export const MAX_MESSAGES = 10;
export const TITLE_MAX_LENGTH = 80;
export const TEMPLATE_MAX_LENGTH = 2000;

const blockedMention = /(^|[^A-Za-z0-9_])@(channel|here|all)($|[^A-Za-z0-9_])/i;

export type MessageRow = JobMessageDraft & {rowKey: string};

export type RowErrors = {title?: string; template?: string};

let nextRowKey = 0;
export function newRowKey(): string {
    nextRowKey += 1;
    return `job-message-${nextRowKey}`;
}

export function newRow(): MessageRow {
    return {rowKey: newRowKey(), title: '', template: ''};
}

function parseMessages(raw: string): JobMessageDraft[] {
    if (!raw) {
        return [];
    }
    try {
        const parsed = JSON.parse(raw);
        return Array.isArray(parsed) ? parsed : [];
    } catch {
        return [];
    }
}

// customRows returns the editable messages. The first "Default" message is the server-managed
// raw-text fallback, so it is never shown; the server restores it on save.
export function customRows(raw: string): MessageRow[] {
    let skippedDefault = false;
    const rows: MessageRow[] = [];
    parseMessages(raw).forEach((message) => {
        const title = message.title ?? '';
        if (!skippedDefault && title.trim() === DEFAULT_TITLE) {
            skippedDefault = true;
            return;
        }
        rows.push({rowKey: newRowKey(), title, template: message.template ?? ''});
    });
    return rows;
}

export function isBlank(row: JobMessageDraft): boolean {
    return row.title.trim() === '' && row.template.trim() === '';
}

// buildPayload puts the Default message first and drops rows the user left completely empty,
// such as the one seeded when the dialog opens.
export function buildPayload(rows: MessageRow[], defaultTemplate: string): JobMessageDraft[] {
    return [
        {title: DEFAULT_TITLE, template: defaultTemplate},
        ...rows.filter((row) => !isBlank(row)).map(({title, template}) => ({title, template})),
    ];
}

export function validateRows(rows: MessageRow[]): Record<string, RowErrors> {
    const errors: Record<string, RowErrors> = {};
    const seen = new Map<string, number>();
    rows.forEach((row) => {
        if (isBlank(row)) {
            return;
        }
        const key = row.title.trim();
        seen.set(key, (seen.get(key) ?? 0) + 1);
    });

    rows.forEach((row) => {
        if (isBlank(row)) {
            return;
        }
        const rowErrors: RowErrors = {};
        const title = row.title.trim();
        if (!title) {
            rowErrors.title = 'Add a title. CI jobs pick this message by its title.';
        } else if (title === DEFAULT_TITLE) {
            rowErrors.title = `"${DEFAULT_TITLE}" is reserved for raw text posts. Choose another title.`;
        } else if (title.length > TITLE_MAX_LENGTH) {
            rowErrors.title = `Keep the title under ${TITLE_MAX_LENGTH} characters.`;
        } else if (blockedMention.test(title)) {
            rowErrors.title = 'Titles cannot contain @channel, @here, or @all.';
        } else if ((seen.get(title) ?? 0) > 1) {
            rowErrors.title = 'Another message already uses this title.';
        }

        const template = row.template;
        if (!template.trim()) {
            rowErrors.template = 'Add the message to post.';
        } else if (blockedMention.test(template)) {
            rowErrors.template = 'Messages cannot contain @channel, @here, or @all.';
        } else if (template.split('{{').length !== template.split('}}').length) {
            rowErrors.template = 'Close every {{ placeholder with }}.';
        }

        if (rowErrors.title || rowErrors.template) {
            errors[row.rowKey] = rowErrors;
        }
    });
    return errors;
}
