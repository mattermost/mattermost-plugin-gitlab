// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useEffect, useRef, useState} from 'react';
import {useDispatch, useSelector} from 'react-redux';
import {Modal} from 'react-bootstrap';

import {getMessageTemplateModal} from 'src/selectors';
import {closeMessageTemplateModal, saveMessageTemplate} from 'src/actions';
import {JobMessageDraft} from 'src/types';

import MessageCard, {FieldMessage} from './message_card';
import {MAX_MESSAGES, MessageRow, RowErrors, TEMPLATE_MAX_LENGTH, buildPayload, customRows, newRow, validateRows} from './message_rows';
import {Markdown, NotifyHelp} from './template_help';

import './message_template_modal.css';

const FORM_ID = 'gitlab-message-template-form';
const TITLE_ID = 'gitlab-message-template-title';

const featureLabels: Record<string, string> = {
    notify: 'Notify messages',
    pipeline: 'Pipeline message',
    deployments: 'Deployment message',
    releases: 'Release message',
};

const MessageTemplateModal = () => {
    const dispatch = useDispatch();
    const modal = useSelector(getMessageTemplateModal);
    const multi = modal.feature === 'notify';

    const [template, setTemplate] = useState('');
    const [rows, setRows] = useState<MessageRow[]>([]);
    const [openKeys, setOpenKeys] = useState<Set<string>>(new Set());
    const [errors, setErrors] = useState<Record<string, RowErrors>>({});
    const [submitted, setSubmitted] = useState(false);
    const [serverError, setServerError] = useState('');
    const [saving, setSaving] = useState(false);
    const [confirmingReset, setConfirmingReset] = useState(false);
    const [focusKey, setFocusKey] = useState('');

    const titleRefs = useRef(new Map<string, HTMLInputElement>());
    const errorRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!modal.visible) {
            return;
        }

        // Always show one editable message: the first saved one, or an empty one to fill in.
        const existing = multi ? customRows(modal.messages) : [];
        const next = existing.length > 0 || !multi ? existing : [newRow()];
        setTemplate(modal.template ?? '');
        setRows(next);
        setOpenKeys(new Set(next.length > 0 ? [next[0].rowKey] : []));
        setErrors({});
        setSubmitted(false);
        setServerError('');
        setSaving(false);
        setConfirmingReset(false);
        setFocusKey(next.length > 0 ? next[0].rowKey : '');
    }, [modal.template, modal.messages, modal.path, modal.feature, modal.visible, multi]);

    // Focus the title of a message that was just shown or added.
    useEffect(() => {
        if (!focusKey) {
            return;
        }
        const input = titleRefs.current.get(focusKey);
        if (input) {
            input.focus();
            setFocusKey('');
        }
    }, [focusKey, rows, openKeys]);

    useEffect(() => {
        if (serverError) {
            errorRef.current?.scrollIntoView?.({block: 'nearest'});
        }
    }, [serverError]);

    if (!modal.visible) {
        return null;
    }

    const close = () => {
        dispatch(closeMessageTemplateModal());
    };

    const applyRows = (next: MessageRow[]) => {
        setRows(next);
        if (submitted) {
            setErrors(validateRows(next));
        }
    };

    const updateRow = (rowKey: string, patch: Partial<JobMessageDraft>) => {
        applyRows(rows.map((row) => (row.rowKey === rowKey ? {...row, ...patch} : row)));
    };

    const removeRow = (rowKey: string) => {
        applyRows(rows.filter((row) => row.rowKey !== rowKey));
        setOpenKeys((current) => {
            const next = new Set(current);
            next.delete(rowKey);
            return next;
        });
    };

    const addRow = () => {
        const row = newRow();
        applyRows(rows.concat(row));

        // Collapse the others so the new message is the one in view.
        setOpenKeys(new Set([row.rowKey]));
        setFocusKey(row.rowKey);
    };

    const toggleRow = (rowKey: string) => {
        setOpenKeys((current) => {
            const next = new Set(current);
            if (next.has(rowKey)) {
                next.delete(rowKey);
            } else {
                next.add(rowKey);
            }
            return next;
        });
    };

    const save = async (clear: boolean) => {
        setServerError('');
        let messages: JobMessageDraft[] = [];
        if (multi && !clear) {
            const found = validateRows(rows);
            setSubmitted(true);
            setErrors(found);
            const invalid = rows.filter((row) => found[row.rowKey]);
            if (invalid.length > 0) {
                setOpenKeys((current) => new Set([...current, ...invalid.map((row) => row.rowKey)]));
                setFocusKey(invalid[0].rowKey);
                return;
            }
            messages = buildPayload(rows, modal.defaultTemplate);
        }

        setSaving(true);
        const result = await saveMessageTemplate({
            channel_id: modal.channelId,
            path: modal.path,
            feature: modal.feature,
            template: clear || multi ? '' : template,
            messages,
            clear,
        })();
        setSaving(false);
        setConfirmingReset(false);
        if ('error' in result) {
            setServerError(result.error?.message || 'Could not save. Try again.');
            return;
        }
        close();
    };

    const handleSubmit = (event: React.FormEvent) => {
        event.preventDefault();
        save(false);
    };

    const resetLabel = multi ? 'Remove all messages' : 'Reset to default';
    const footerLeading = confirmingReset ? (
        <div
            className='gitlab-message-template__confirm'
            role='group'
            aria-label={resetLabel}
        >
            <span>{multi ? 'Remove every message for this channel?' : 'Go back to the standard card?'}</span>
            <button
                type='button'
                className='btn btn-sm gitlab-message-template__danger'
                disabled={saving}
                onClick={() => save(true)}
            >
                {multi ? 'Remove all' : 'Reset'}
            </button>
            <button
                type='button'
                className='btn btn-sm btn-quaternary'
                disabled={saving}
                onClick={() => setConfirmingReset(false)}
            >
                {'Keep'}
            </button>
        </div>
    ) : (
        <button
            type='button'
            className='gitlab-message-template__reset'
            disabled={saving}
            onClick={() => setConfirmingReset(true)}
        >
            {resetLabel}
        </button>
    );

    const atLimit = rows.length >= MAX_MESSAGES;

    return (
        <Modal
            dialogClassName='modal--scroll gitlab-message-template'
            show={true}
            onHide={close}
            {...(multi ? {bsSize: 'large'} : {})}
            backdrop='static'
            aria-labelledby={TITLE_ID}
        >
            <Modal.Header closeButton={true}>
                <div>
                    <Modal.Title id={TITLE_ID}>
                        {featureLabels[modal.feature] ?? `${modal.feature} message`}
                    </Modal.Title>
                    <div className='gitlab-message-template__subtitle'>{modal.path}</div>
                </div>
            </Modal.Header>
            <Modal.Body className='gitlab-message-template__body'>
                <form
                    id={FORM_ID}
                    className='gitlab-message-template__form'
                    onSubmit={handleSubmit}
                    noValidate={true}
                >
                    {serverError && (
                        <div
                            ref={errorRef}
                            role='alert'
                            className='gitlab-message-template__alert'
                        >
                            <i
                                className='icon icon-alert-outline'
                                aria-hidden={true}
                            />
                            <span>{serverError}</span>
                        </div>
                    )}
                    {multi ? (
                        <>
                            {modal.help && <NotifyHelp help={modal.help}/>}
                            <div className='gitlab-message-template__list'>
                                {rows.map((row) => (
                                    <MessageCard
                                        key={row.rowKey}
                                        ref={(input) => {
                                            if (input) {
                                                titleRefs.current.set(row.rowKey, input);
                                            } else {
                                                titleRefs.current.delete(row.rowKey);
                                            }
                                        }}
                                        row={row}
                                        open={openKeys.has(row.rowKey)}
                                        errors={errors[row.rowKey]}
                                        onToggle={() => toggleRow(row.rowKey)}
                                        onChange={(patch) => updateRow(row.rowKey, patch)}
                                        onRemove={() => removeRow(row.rowKey)}
                                    />
                                ))}
                            </div>
                            <div className='gitlab-message-template__add'>
                                <button
                                    type='button'
                                    className='btn btn-sm btn-tertiary'
                                    disabled={atLimit}
                                    onClick={addRow}
                                >
                                    <i
                                        className='icon icon-plus'
                                        aria-hidden={true}
                                    />
                                    {'Add message'}
                                </button>
                                {atLimit && (
                                    <span className='gitlab-message-template__hint'>
                                        {`A channel can have up to ${MAX_MESSAGES} messages.`}
                                    </span>
                                )}
                            </div>
                        </>
                    ) : (
                        <>
                            <div className='gitlab-field'>
                                <label htmlFor='gitlab-message-template'>{'Message'}</label>
                                <textarea
                                    id='gitlab-message-template'
                                    className='form-control'
                                    rows={10}
                                    autoFocus={true}
                                    maxLength={TEMPLATE_MAX_LENGTH}
                                    value={template}
                                    placeholder='Leave empty to use the standard card.'
                                    onChange={(event) => setTemplate(event.target.value)}
                                />
                                <FieldMessage
                                    id='gitlab-message-template-message'
                                    info=''
                                    count={`${template.length}/${TEMPLATE_MAX_LENGTH}`}
                                />
                            </div>
                            {modal.help && <Markdown text={modal.help}/>}
                        </>
                    )}
                </form>
            </Modal.Body>
            <Modal.Footer className='gitlab-message-template__footer'>
                <div className='gitlab-message-template__footer-leading'>{footerLeading}</div>
                <button
                    type='button'
                    className='btn btn-tertiary'
                    disabled={saving}
                    onClick={close}
                >
                    {'Cancel'}
                </button>
                <button
                    type='submit'
                    form={FORM_ID}
                    className='btn btn-primary'
                    disabled={saving}
                >
                    {saving && !confirmingReset ? 'Saving...' : 'Save'}
                </button>
            </Modal.Footer>
        </Modal>
    );
};

export default MessageTemplateModal;
