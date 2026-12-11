// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {forwardRef, useRef} from 'react';

import {Icon} from '@mattermost/compass-ui/components/icon';
import {IconButton} from '@mattermost/compass-ui/components/icon-button';
import {TextArea} from '@mattermost/compass-ui/components/text-area';
import {TextInput} from '@mattermost/compass-ui/components/text-input';
import {ChevronDownIcon, ChevronRightIcon, TrashCanOutlineIcon} from '@mattermost/compass-icons/components';

import {JobMessageDraft} from 'src/types';

import {MessageRow, RowErrors, TEMPLATE_MAX_LENGTH, TITLE_MAX_LENGTH} from './message_rows';
import {insertAt} from './notify_values';
import ValuesPanel from './values_panel';

type Props = {
    row: MessageRow;
    open: boolean;
    errors?: RowErrors;
    onToggle: () => void;
    onChange: (patch: Partial<JobMessageDraft>) => void;
    onRemove: () => void;
};

// MessageCard is one titled notify message: a header that collapses it, and its two fields.
const MessageCard = forwardRef<HTMLInputElement, Props>(({row, open, errors, onToggle, onChange, onRemove}, titleRef) => {
    const name = row.title.trim() || 'Untitled message';
    const bodyId = `${row.rowKey}-body`;
    const hasError = Boolean(errors?.title || errors?.template);
    const templateRef = useRef<HTMLTextAreaElement>(null);

    // Insert {{key}} at the cursor, or at the end when the field was never focused.
    const insertValue = (key: string) => {
        const field = templateRef.current;
        const start = field?.selectionStart ?? row.template.length;
        const end = field?.selectionEnd ?? row.template.length;
        const next = insertAt(row.template, `{{${key}}}`, start, end);
        if (next.value.length > TEMPLATE_MAX_LENGTH) {
            return;
        }
        onChange({template: next.value});
        window.requestAnimationFrame(() => {
            field?.focus();
            field?.setSelectionRange(next.caret, next.caret);
        });
    };

    return (
        <section
            className={`gitlab-message-card${hasError ? ' gitlab-message-card--invalid' : ''}`}
            aria-label={name}
        >
            <div className='gitlab-message-card__header'>
                <button
                    type='button'
                    className='gitlab-message-card__toggle'
                    aria-expanded={open}
                    aria-controls={bodyId}
                    onClick={onToggle}
                >
                    <Icon
                        size='16'
                        glyph={open ? <ChevronDownIcon/> : <ChevronRightIcon/>}
                    />
                    <span className={row.title.trim() ? 'gitlab-message-card__title' : 'gitlab-message-card__title gitlab-message-card__title--empty'}>
                        {name}
                    </span>
                    {!open && hasError && (
                        <span className='gitlab-message-card__badge'>{'Needs attention'}</span>
                    )}
                </button>
                <IconButton
                    type='button'
                    size='small'
                    destructive={true}
                    aria-label={`Remove ${name}`}
                    title='Remove message'
                    icon={<Icon glyph={<TrashCanOutlineIcon/>}/>}
                    onClick={onRemove}
                />
            </div>
            <div
                id={bodyId}
                className='gitlab-message-card__body'
                hidden={!open}
            >
                <TextInput
                    ref={titleRef}
                    id={`${row.rowKey}-title`}
                    label='Title'
                    value={row.title}
                    placeholder='e.g. Coverage Report'
                    maxLength={TITLE_MAX_LENGTH}
                    invalid={Boolean(errors?.title)}
                    message={errors?.title ?? 'Set "message" in the CI request to this exact title.'}
                    messageTone={errors?.title ? 'error' : 'info'}
                    onChange={(event) => onChange({title: event.target.value})}
                />
                <TextArea
                    id={`${row.rowKey}-template`}
                    ref={templateRef}
                    label='Message'
                    rows={6}
                    value={row.template}
                    placeholder={'### Coverage {{coverage}}\n**Package**: {{package}}'}
                    maxLength={TEMPLATE_MAX_LENGTH}
                    showCharacterCount={true}
                    invalid={Boolean(errors?.template)}
                    message={errors?.template ?? 'Markdown. {{name}} is filled from "values" in the CI request; any lowercase name works.'}
                    messageTone={errors?.template ? 'error' : 'info'}
                    onChange={(event) => onChange({template: event.target.value})}
                />
                <ValuesPanel onInsert={insertValue}/>
            </div>
        </section>
    );
});

MessageCard.displayName = 'MessageCard';

export default MessageCard;
