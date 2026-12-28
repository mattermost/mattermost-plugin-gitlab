// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useState, useEffect, useRef} from 'react';
import ReactSelect, {OnChangeValue} from 'react-select';
import {Theme} from 'mattermost-redux/selectors/entities/preferences';

import {getStyleForReactSelect} from 'src/utils/styles';

import {OnChangeType, SelectionType, ErrorType} from 'src/types/common';

import Setting from './setting';

type PropTypes = {
    isMulti: boolean;
    projectName: string;
    theme: Theme;
    label: string;
    onChange: (value: OnChangeType) => void;
    loadOptions: () => Promise<Array<SelectionType>>,
    selection: OnChangeType;
};

const IssueAttributeSelector = ({isMulti, projectName, theme, label, onChange, loadOptions, selection}: PropTypes) => {
    const [options, setOptions] = useState<SelectionType[]>([]);
    const [isLoading, setIsLoading] = useState<boolean>(false);
    const [error, setError] = useState<string>('');

    // Options load asynchronously, so filter against what is selected when they arrive.
    const selectionRef = useRef(selection);
    selectionRef.current = selection;

    useEffect(() => {
        let isStale = false;

        const loadSelectOptions = async () => {
            setIsLoading(true);

            let loadedOptions: SelectionType[] = [];
            let errorMessage = '';
            try {
                loadedOptions = await loadOptions();
            } catch (e) {
                errorMessage = (e as ErrorType).message;
            }

            // Another project was selected in the meantime
            if (isStale) {
                return;
            }

            filterSelection(loadedOptions);
            setOptions(loadedOptions);
            setIsLoading(false);
            setError(errorMessage);
        };

        if (projectName) {
            loadSelectOptions();
        }

        return () => {
            isStale = true;
        };
    }, [projectName]);

    const filterSelection = (loadedOptions: Array<SelectionType>) => {
        const currentSelection = selectionRef.current;
        if (!currentSelection) {
            return;
        }

        if (isMulti) {
            const selectionValues = (currentSelection as SelectionType[]).map((s) => s.value);
            const filtered = loadedOptions.filter((option) => selectionValues.includes(option.value));
            onChange(filtered);
            return;
        }

        for (const option of loadedOptions) {
            if (option.value === (currentSelection as SelectionType).value) {
                onChange(option);
                return;
            }
        }

        onChange(null);
    };

    const onChangeHandler = (newValue: OnChangeValue<OnChangeType, boolean>) => {
        onChange(newValue as OnChangeType);
    };

    return (
        <Setting
            label={label}
        >
            <>
                <ReactSelect
                    isMulti={isMulti}
                    isClearable={true}
                    placeholder={'Select...'}
                    noOptionsMessage={() => (projectName ? 'No options' : 'Please select a project first')}
                    closeMenuOnSelect={!isMulti}
                    menuPortalTarget={document.body}
                    menuPlacement='auto'
                    hideSelectedOptions={isMulti}
                    onChange={onChangeHandler}
                    options={options}
                    isLoading={isLoading}
                    styles={getStyleForReactSelect(theme)}
                    value={selection}
                />
                {error && (
                    <p className='alert alert-danger'>
                        <i
                            className='fa fa-warning'
                            title='Warning Icon'
                        />
                        <span> {error}</span>
                    </p>
                )}
            </>
        </Setting>
    );
};

export default IssueAttributeSelector;
