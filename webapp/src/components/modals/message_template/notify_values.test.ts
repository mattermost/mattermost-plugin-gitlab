// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {insertAt} from './notify_values';

describe('insertAt', () => {
    test('replaces the selection and returns the caret after the insert', () => {
        expect(insertAt('Coverage X%', '{{coverage}}', 9, 10)).toEqual({value: 'Coverage {{coverage}}%', caret: 21});
    });
});
