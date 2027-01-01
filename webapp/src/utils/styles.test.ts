// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {describe, expect, it} from '@jest/globals';
import {Theme} from 'mattermost-redux/selectors/entities/preferences';

import {getStyleForReactSelect} from './styles';

describe('getStyleForReactSelect', () => {
    const theme = {centerChannelBg: '#ffffff', centerChannelColor: '#3f4350'} as Theme;

    it('returns an empty object when no theme is provided', () => {
        expect(getStyleForReactSelect()).toEqual({});
        expect(getStyleForReactSelect(null)).toEqual({});
    });

    it('returns style functions for the react-select parts', () => {
        const styles = getStyleForReactSelect(theme);

        expect(Object.keys(styles).sort()).toEqual([
            'clearIndicator',
            'control',
            'dropdownIndicator',
            'indicatorSeparator',
            'input',
            'menu',
            'menuPortal',
            'multiValue',
            'multiValueLabel',
            'multiValueRemove',
            'option',
            'placeholder',
            'singleValue',
        ]);
    });

    it('applies theme colors and preserves provided styles', () => {
        const styles = getStyleForReactSelect(theme);
        const provided = {fontSize: '14px'};

        const control = styles.control?.(provided, {isFocused: true} as never);
        expect(control).toMatchObject({
            fontSize: '14px',
            color: theme.centerChannelColor,
            background: theme.centerChannelBg,
            borderRadius: '2px',
        });

        const option = styles.option?.(provided, {isFocused: false, isDisabled: true} as never);
        expect(option).toMatchObject({
            background: theme.centerChannelBg,
            cursor: 'not-allowed',
            color: theme.centerChannelColor,
        });

        const menuPortal = styles.menuPortal?.(provided, {} as never);
        expect(menuPortal).toMatchObject({fontSize: '14px', zIndex: 9999});
    });
});
