// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {forwardRef, useRef} from 'react';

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

export function FieldMessage({id, error, info, count}: {id: string; error?: string; info: string; count?: string}) {
    return (
        <div className='gitlab-field__message'>
            <span
                id={id}
                className={error ? 'gitlab-field__error' : 'gitlab-field__info'}
            >
                {error ?? info}
            </span>
            {count && <span className='gitlab-field__count'>{count}</span>}
        </div>
    );
}

// MessageCard is one titled notify message: a header that collapses it, and its two fields.
const MessageCard = forwardRef<HTMLInputElement, Props>(({row, open, errors, onToggle, onChange, onRemove}: Props, titleRef) => {
    const name = row.title.trim() || 'Untitled message';
    const bodyId = `${row.rowKey}-body`;
    const titleId = `${row.rowKey}-title`;
    const templateId = `${row.rowKey}-template`;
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
                    <i
                        className={`icon ${open ? 'icon-chevron-down' : 'icon-chevron-right'}`}
                        aria-hidden={true}
                    />
                    <span className={row.title.trim() ? 'gitlab-message-card__title' : 'gitlab-message-card__title gitlab-message-card__title--empty'}>
                        {name}
                    </span>
                    {!open && hasError && (
                        <span className='gitlab-message-card__badge'>{'Needs attention'}</span>
                    )}
                </button>
                <button
                    type='button'
                    className='gitlab-message-card__remove'
                    aria-label={`Remove ${name}`}
                    title='Remove message'
                    onClick={onRemove}
                >
                    <i
                        className='icon icon-trash-can-outline'
                        aria-hidden={true}
                    />
                </button>
            </div>
            <div
                id={bodyId}
                className='gitlab-message-card__body'
                hidden={!open}
            >
                <div className='gitlab-field'>
                    <label htmlFor={titleId}>{'Title'}</label>
                    <input
                        ref={titleRef}
                        id={titleId}
                        className={`form-control${errors?.title ? ' gitlab-field__input--invalid' : ''}`}
                        type='text'
                        value={row.title}
                        placeholder='e.g. Coverage Report'
                        maxLength={TITLE_MAX_LENGTH}
                        aria-invalid={Boolean(errors?.title)}
                        aria-describedby={`${titleId}-message`}
                        onChange={(event) => onChange({title: event.target.value})}
                    />
                    <FieldMessage
                        id={`${titleId}-message`}
                        error={errors?.title}
                        info='Set "message" in the CI request to this exact title.'
                    />
                </div>
                <div className='gitlab-field'>
                    <label htmlFor={templateId}>{'Message'}</label>
                    <textarea
                        ref={templateRef}
                        id={templateId}
                        className={`form-control${errors?.template ? ' gitlab-field__input--invalid' : ''}`}
                        rows={6}
                        value={row.template}
                        placeholder={'### Coverage {{coverage}}\n**Package**: {{package}}'}
                        maxLength={TEMPLATE_MAX_LENGTH}
                        aria-invalid={Boolean(errors?.template)}
                        aria-describedby={`${templateId}-message`}
                        onChange={(event) => onChange({template: event.target.value})}
                    />
                    <FieldMessage
                        id={`${templateId}-message`}
                        error={errors?.template}
                        info='Markdown. {{name}} is filled from "values" in the CI request; any lowercase name works.'
                        count={`${row.template.length}/${TEMPLATE_MAX_LENGTH}`}
                    />
                </div>
                <ValuesPanel onInsert={insertValue}/>
            </div>
        </section>
    );
});

MessageCard.displayName = 'MessageCard';

export default MessageCard;
