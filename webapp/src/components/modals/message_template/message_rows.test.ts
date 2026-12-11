// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {buildPayload, customRows, newRow, validateRows, MessageRow} from './message_rows';

const row = (title: string, template: string): MessageRow => ({...newRow(), title, template});
const titles = (rows: MessageRow[]) => rows.map(({title}) => title);

describe('customRows', () => {
    test('hides the first Default message and keeps the rest in order', () => {
        const raw = JSON.stringify([
            {title: 'Default', template: '{{text}}'},
            {title: 'Coverage Report', template: '{{coverage}}'},
            {title: 'Test Report', template: '{{passed}}'},
        ]);
        expect(titles(customRows(raw))).toEqual(['Coverage Report', 'Test Report']);
    });

    test('returns nothing for empty or broken JSON', () => {
        expect(customRows('')).toEqual([]);
        expect(customRows('{not json')).toEqual([]);
        expect(customRows('{"title":"x"}')).toEqual([]);
    });
});

describe('buildPayload', () => {
    test('puts Default first and drops untouched empty rows', () => {
        const payload = buildPayload([row('', ''), row('Coverage Report', '{{coverage}}')], '{{text}}');
        expect(payload).toEqual([
            {title: 'Default', template: '{{text}}'},
            {title: 'Coverage Report', template: '{{coverage}}'},
        ]);
    });
});

describe('validateRows', () => {
    test('ignores a completely empty row', () => {
        expect(validateRows([row('', '')])).toEqual({});
    });

    test('flags a missing title and a missing message', () => {
        const noTitle = row('', '{{coverage}}');
        const noTemplate = row('Coverage Report', '  ');
        const errors = validateRows([noTitle, noTemplate]);
        expect(errors[noTitle.rowKey].title).toMatch(/Add a title/);
        expect(errors[noTemplate.rowKey].template).toMatch(/Add the message/);
    });

    test('flags duplicate and reserved titles', () => {
        const first = row('Coverage Report', 'a');
        const second = row(' Coverage Report ', 'b');
        const reserved = row('Default', 'c');
        const errors = validateRows([first, second, reserved]);
        expect(errors[first.rowKey].title).toMatch(/already uses/);
        expect(errors[second.rowKey].title).toMatch(/already uses/);
        expect(errors[reserved.rowKey].title).toMatch(/reserved/);
    });

    test('matches the server rules for mentions and placeholders', () => {
        const mention = row('Report', 'ping @channel');
        const email = row('Mail', 'sent to ops@here.example');
        const open = row('Open', '{{coverage');
        const errors = validateRows([mention, email, open]);
        expect(errors[mention.rowKey].template).toMatch(/@channel/);
        expect(errors[email.rowKey]).toBeUndefined();
        expect(errors[open.rowKey].template).toMatch(/Close every/);
    });
});
