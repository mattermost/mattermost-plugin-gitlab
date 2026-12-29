// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useState} from 'react';
import {act, fireEvent, render, screen} from '@testing-library/react';
import '@testing-library/jest-dom';
import {Theme} from 'mattermost-redux/selectors/entities/preferences';

import {OnChangeType, SelectionType} from 'src/types/common';

import IssueAttributeSelector from './issue_attribute_selector';

const theme = {centerChannelBg: '#ffffff', centerChannelColor: '#3f4350'} as Theme;

const bug = {value: 'bug', label: 'bug'};
const feature = {value: 'feature', label: 'feature'};
const docs = {value: 'docs', label: 'docs'};

type Load = {
    resolve: (options: SelectionType[]) => void;
    reject: (error: Error) => void;
};

let loads: Load[];
const loadOptions = jest.fn(() => new Promise<SelectionType[]>((resolve, reject) => {
    loads.push({resolve, reject});
}));

const Harness = ({projectName, isMulti = true}: {projectName: string; isMulti?: boolean}) => {
    const [selection, setSelection] = useState<OnChangeType>(isMulti ? [] : null);

    return (
        <>
            <IssueAttributeSelector
                isMulti={isMulti}
                projectName={projectName}
                theme={theme}
                label='Labels'
                onChange={setSelection}
                loadOptions={loadOptions}
                selection={selection}
            />
            <output>{([] as SelectionType[]).concat(selection ?? []).map((s) => s.label).join(',')}</output>
        </>
    );
};

const pick = (label: string) => {
    fireEvent.keyDown(screen.getByRole('combobox'), {key: 'ArrowDown'});
    fireEvent.click(screen.getByRole('option', {name: label}));
};

const resolveLoad = (index: number, options: SelectionType[]) => act(async () => loads[index].resolve(options));

const rejectLoad = (index: number, message: string) => act(async () => loads[index].reject(new Error(message)));

const expectSelected = (labels: string) => expect(screen.getByRole('status')).toHaveTextContent(new RegExp(`^${labels}$`));

describe('IssueAttributeSelector', () => {
    beforeEach(() => {
        loads = [];
        loadOptions.mockClear();
    });

    test('loads options once per project', async () => {
        const {rerender} = render(<Harness projectName='group/one'/>);
        expect(loadOptions).toHaveBeenCalledTimes(1);

        await resolveLoad(0, [bug]);
        pick('bug');
        expect(loadOptions).toHaveBeenCalledTimes(1);

        rerender(<Harness projectName='group/two'/>);
        expect(loadOptions).toHaveBeenCalledTimes(2);
    });

    test.each([true, false])('keeps a pick made while options are loading (isMulti: %s)', async (isMulti) => {
        const {rerender} = render(
            <Harness
                projectName='group/one'
                isMulti={isMulti}
            />,
        );
        await resolveLoad(0, [bug, feature]);
        pick('feature');

        rerender(
            <Harness
                projectName='group/two'
                isMulti={isMulti}
            />,
        );
        pick('bug');
        await resolveLoad(1, [bug, docs]);

        expectSelected('bug');
    });

    test('drops only the selections the new project does not have', async () => {
        const {rerender} = render(<Harness projectName='group/one'/>);
        await resolveLoad(0, [bug, feature]);
        pick('bug');
        pick('feature');
        expectSelected('bug,feature');

        rerender(<Harness projectName='group/two'/>);
        await resolveLoad(1, [bug, docs]);

        expectSelected('bug');
    });

    test('ignores options that arrive for a previously selected project', async () => {
        const {rerender} = render(<Harness projectName='group/one'/>);
        rerender(<Harness projectName='group/two'/>);

        await resolveLoad(1, [docs]);
        pick('docs');
        await resolveLoad(0, [bug]);

        expectSelected('docs');
    });

    test('shows an error and clears the selection when loading fails', async () => {
        const {rerender} = render(<Harness projectName='group/one'/>);
        await resolveLoad(0, [bug]);
        pick('bug');

        rerender(<Harness projectName='group/two'/>);
        await rejectLoad(1, 'failed to load labels');

        expect(screen.getByText('failed to load labels')).toBeInTheDocument();
        expectSelected('');
    });
});
