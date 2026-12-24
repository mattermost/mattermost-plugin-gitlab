// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React from 'react';

import {Button} from '@mattermost/compass-ui/components/button';

import {SUGGESTED_VALUES} from './notify_values';

// ValuesPanel offers a few placeholder names to insert into a notify message.
export default function ValuesPanel({onInsert}: {onInsert: (key: string) => void}) {
    return (
        <div
            className='gitlab-notify-values'
            role='group'
            aria-label='Suggested values'
        >
            <span className='gitlab-notify-values__hint'>{'Suggested:'}</span>
            {SUGGESTED_VALUES.map((value) => (
                <Button
                    key={value.key}
                    type='button'
                    emphasis='tertiary'
                    size='x-small'
                    className='gitlab-notify-values__chip'
                    title={value.hint}
                    aria-label={`Insert {{${value.key}}}`}
                    onClick={() => onInsert(value.key)}
                >
                    {`{{${value.key}}}`}
                </Button>
            ))}
        </div>
    );
}
